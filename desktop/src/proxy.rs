// The full dashboard inside the app. Each server gets a private address on this computer
// (http://127.0.0.1:<port>) that serves the dashboard bundled into the app and forwards its /api
// calls to the server with the token from the keychain. The page never sees the token, and no
// sign-in is needed. What a token may not do (passwords, 2FA, tokens, the team) stays in the browser.
//
// Only the app's own window gets in: it opens the address with a one-time secret that becomes a
// SameSite=Strict, HttpOnly cookie. Other sites in a browser can't send that cookie, and a Host
// check stops DNS rebinding. The dashboard opens in the app's main window; its back button posts
// to /__ossr/back, which takes the window back to the list of servers.
//
// Two more things only the app can do for the page: /__ossr/browser opens a link in the system
// browser (GitHub, and the sign-in pages a token can't use), and /__ossr/ports opens local
// connections to services (ports.rs).
use axum::{
    body::{to_bytes, Body},
    extract::{Request, State},
    http::{header, HeaderMap, HeaderValue, Method, StatusCode},
    response::{IntoResponse, Response},
    Router,
};
use include_dir::{include_dir, Dir};
use std::{collections::HashMap, sync::Arc, sync::Mutex, time::Duration};

static DASHBOARD: Dir = include_dir!("$CARGO_MANIFEST_DIR/../web/dist");

const COOKIE: &str = "ossr_desktop";
const MAX_BODY: usize = 32 << 20; // the largest upload the panel takes (a Compose file, variables)
const CSP: &str = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'";

/// Called when the dashboard's back button is pressed.
pub type OnBack = Arc<dyn Fn() + Send + Sync>;

struct Proxy {
    ports: crate::ports::Ports,
    target: crate::ports::Target,
    base: String,
    on_back: OnBack,
    token: String,
    secret: String,
    host: String,
    client: reqwest::Client,
}

struct Running {
    url: String,
    task: tauri::async_runtime::JoinHandle<()>,
}

/// One proxy per server, started the first time its dashboard opens.
#[derive(Default)]
pub struct Proxies(Mutex<HashMap<String, Running>>);

impl Proxies {
    /// The address that opens `server`'s dashboard, starting its proxy if needed.
    pub async fn open(&self, server: &str, base: &str, token: &str, on_back: OnBack) -> Result<String, String> {
        if let Some(r) = self.0.lock().unwrap().get(server) {
            return Ok(r.url.clone());
        }
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.map_err(|e| e.to_string())?;
        let port = listener.local_addr().map_err(|e| e.to_string())?.port();
        let secret = random_hex(32)?;
        let target = crate::ports::Target {
            base: base.to_string(),
            token: token.to_string(),
            client: reqwest::Client::builder().http1_only().connect_timeout(Duration::from_secs(15)).build().map_err(|e| e.to_string())?,
        };
        let state = Arc::new(Proxy {
            ports: Default::default(),
            target,
            base: base.to_string(),
            on_back,
            token: token.to_string(),
            secret: secret.clone(),
            host: format!("127.0.0.1:{port}"),
            // No overall timeout: log streams stay open for as long as the window shows them.
            client: reqwest::Client::builder().connect_timeout(Duration::from_secs(15)).build().map_err(|e| e.to_string())?,
        });
        let app = Router::new().fallback(handle).with_state(state);
        let task = tauri::async_runtime::spawn(async move {
            let _ = axum::serve(listener, app).await;
        });
        let url = format!("http://127.0.0.1:{port}/__ossr/open?k={secret}");
        self.0.lock().unwrap().insert(server.to_string(), Running { url: url.clone(), task });
        Ok(url)
    }

    /// Stops a server's proxy (it was removed from the app).
    pub fn close(&self, server: &str) {
        if let Some(r) = self.0.lock().unwrap().remove(server) {
            r.task.abort();
        }
    }
}

fn random_hex(bytes: usize) -> Result<String, String> {
    let mut b = vec![0u8; bytes];
    getrandom::fill(&mut b).map_err(|e| e.to_string())?;
    Ok(b.iter().map(|x| format!("{x:02x}")).collect())
}

/// Equal in constant time, so the secret can't be guessed byte by byte from timing.
fn same(a: &str, b: &str) -> bool {
    a.len() == b.len() && a.bytes().zip(b.bytes()).fold(0u8, |acc, (x, y)| acc | (x ^ y)) == 0
}

fn cookie(headers: &HeaderMap) -> Option<String> {
    headers
        .get_all(header::COOKIE)
        .iter()
        .filter_map(|v| v.to_str().ok())
        .flat_map(|v| v.split(';'))
        .find_map(|kv| kv.trim().strip_prefix(&format!("{COOKIE}=")).map(String::from))
}

fn error(status: StatusCode, msg: &str) -> Response {
    (status, [(header::CONTENT_TYPE, "application/json")], serde_json::json!({ "error": msg }).to_string()).into_response()
}

async fn handle(State(p): State<Arc<Proxy>>, req: Request) -> Response {
    if req.headers().get(header::HOST).and_then(|h| h.to_str().ok()) != Some(p.host.as_str()) {
        return error(StatusCode::FORBIDDEN, "wrong host");
    }
    let path = req.uri().path().to_string();
    if path == "/__ossr/open" {
        let key = req.uri().query().unwrap_or_default().strip_prefix("k=").unwrap_or_default();
        if !same(key, &p.secret) {
            return error(StatusCode::FORBIDDEN, "open the dashboard from the OSS Railway app");
        }
        return Response::builder()
            .status(StatusCode::SEE_OTHER)
            .header(header::LOCATION, "/")
            .header(header::SET_COOKIE, format!("{COOKIE}={}; Path=/; HttpOnly; SameSite=Strict", p.secret))
            .body(Body::empty())
            .unwrap();
    }
    if !cookie(req.headers()).is_some_and(|c| same(&c, &p.secret)) {
        return error(StatusCode::FORBIDDEN, "open the dashboard from the OSS Railway app");
    }
    if path == "/__ossr/back" && req.method() == Method::POST {
        (p.on_back)();
        return StatusCode::NO_CONTENT.into_response();
    }
    if path == "/__ossr/browser" && req.method() == Method::POST {
        return browser(&p, req).await;
    }
    if path == "/__ossr/ports" {
        return ports(&p, req).await;
    }
    if path.starts_with("/api/") {
        return forward(&p, req).await;
    }
    asset(&path)
}

async fn json_body(req: Request) -> Option<serde_json::Value> {
    let is_json = req.headers().get(header::CONTENT_TYPE).is_some_and(|v| v.as_bytes().starts_with(b"application/json"));
    let body = to_bytes(req.into_body(), 64 << 10).await.ok()?;
    if is_json { serde_json::from_slice(&body).ok() } else { None }
}

/// The link to open: an http(s) URL, or a path on the server ("/#/settings/github").
fn browser_url(base: &str, link: &str) -> Option<String> {
    let full = if link.starts_with('/') && !link.starts_with("//") { format!("{base}{link}") } else { link.to_string() };
    let u = url::Url::parse(&full).ok()?;
    matches!(u.scheme(), "http" | "https").then(|| u.to_string())
}

/// POST /__ossr/browser {url}: opens the link in the system browser.
async fn browser(p: &Proxy, req: Request) -> Response {
    let Some(link) = json_body(req).await.and_then(|v| v["url"].as_str().map(String::from)) else {
        return error(StatusCode::BAD_REQUEST, "url missing");
    };
    let Some(url) = browser_url(&p.base, &link) else { return error(StatusCode::BAD_REQUEST, "only web links open in the browser") };
    match open_in_browser(&url) {
        Ok(()) => StatusCode::NO_CONTENT.into_response(),
        Err(e) => error(StatusCode::INTERNAL_SERVER_ERROR, &format!("could not open the browser: {e}")),
    }
}

fn open_in_browser(url: &str) -> std::io::Result<()> {
    #[cfg(target_os = "windows")]
    let mut cmd = std::process::Command::new("rundll32");
    #[cfg(target_os = "windows")]
    cmd.args(["url.dll,FileProtocolHandler", url]);
    #[cfg(target_os = "macos")]
    let mut cmd = std::process::Command::new("open");
    #[cfg(target_os = "macos")]
    cmd.arg(url);
    #[cfg(not(any(target_os = "windows", target_os = "macos")))]
    let mut cmd = std::process::Command::new("xdg-open");
    #[cfg(not(any(target_os = "windows", target_os = "macos")))]
    cmd.arg(url);
    cmd.spawn().map(|_| ())
}

/// GET lists local connections, POST {service, port} opens one, DELETE ?service=<id> closes it.
async fn ports(p: &Proxy, req: Request) -> Response {
    let json = |v: serde_json::Value| ([(header::CONTENT_TYPE, "application/json")], v.to_string()).into_response();
    match req.method().clone() {
        Method::GET => json(serde_json::json!(p.ports.list())),
        Method::POST => {
            let Some(v) = json_body(req).await else { return error(StatusCode::BAD_REQUEST, "invalid request body") };
            let Some(service) = v["service"].as_i64() else { return error(StatusCode::BAD_REQUEST, "service missing") };
            let preferred = v["port"].as_u64().and_then(|n| u16::try_from(n).ok()).unwrap_or(0);
            match p.ports.open(p.target.clone(), service, preferred).await {
                Ok(port) => json(serde_json::json!(port)),
                Err(e) => error(StatusCode::BAD_GATEWAY, &e),
            }
        }
        Method::DELETE => {
            let service = req.uri().query().and_then(|q| q.strip_prefix("service=")).and_then(|s| s.parse().ok());
            let Some(service) = service else { return error(StatusCode::BAD_REQUEST, "service missing") };
            p.ports.close(service);
            StatusCode::NO_CONTENT.into_response()
        }
        _ => error(StatusCode::METHOD_NOT_ALLOWED, "method not allowed"),
    }
}

async fn forward(p: &Proxy, req: Request) -> Response {
    let (parts, body) = req.into_parts();
    if parts.uri.path().contains("..") {
        return error(StatusCode::BAD_REQUEST, "bad path");
    }
    let Ok(body) = to_bytes(body, MAX_BODY).await else { return error(StatusCode::PAYLOAD_TOO_LARGE, "request too large") };
    let url = format!("{}{}", p.base, parts.uri.path_and_query().map(|x| x.as_str()).unwrap_or("/"));
    let method = reqwest::Method::from_bytes(parts.method.as_str().as_bytes()).unwrap_or(reqwest::Method::GET);
    // Only what the panel needs: the token replaces the browser's cookies and CSRF header.
    let mut out = p.client.request(method, url).bearer_auth(&p.token);
    for h in [header::CONTENT_TYPE, header::ACCEPT] {
        if let Some(v) = parts.headers.get(&h) {
            out = out.header(h.as_str(), v.as_bytes());
        }
    }
    if parts.method != Method::GET && parts.method != Method::HEAD {
        out = out.body(body);
    }
    let res = match out.send().await {
        Ok(r) => r,
        Err(e) => return error(StatusCode::BAD_GATEWAY, &format!("could not reach the server: {e}")),
    };
    let mut b = Response::builder().status(res.status().as_u16());
    for h in [header::CONTENT_TYPE, header::CONTENT_DISPOSITION, header::CACHE_CONTROL] {
        if let Some(v) = res.headers().get(h.as_str()).and_then(|v| HeaderValue::from_bytes(v.as_bytes()).ok()) {
            b = b.header(h, v);
        }
    }
    // Streamed, so live logs arrive line by line.
    b.body(Body::from_stream(res.bytes_stream())).unwrap_or_else(|_| error(StatusCode::BAD_GATEWAY, "bad reply from the server"))
}

fn asset(path: &str) -> Response {
    let name = path.trim_start_matches('/');
    let file = DASHBOARD.get_file(if name.is_empty() { "index.html" } else { name }).or_else(|| DASHBOARD.get_file("index.html"));
    let Some(file) = file else { return error(StatusCode::NOT_FOUND, "dashboard missing from this build") };
    let name = file.path().to_string_lossy();
    let kind = match name.rsplit('.').next().unwrap_or_default() {
        "html" => "text/html; charset=utf-8",
        "js" => "text/javascript",
        "css" => "text/css",
        "svg" => "image/svg+xml",
        "png" => "image/png",
        "ico" => "image/x-icon",
        "woff2" => "font/woff2",
        "json" => "application/json",
        _ => "application/octet-stream",
    };
    // Hashed asset names never change, so they can be cached; index.html must not be.
    let cache = if name.starts_with("assets/") { "public, max-age=31536000, immutable" } else { "no-store" };
    (
        [(header::CONTENT_TYPE, kind), (header::CACHE_CONTROL, cache), (header::CONTENT_SECURITY_POLICY, CSP), (header::X_CONTENT_TYPE_OPTIONS, "nosniff")],
        file.contents(),
    )
        .into_response()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn secrets_and_cookies() {
        assert!(same("abc", "abc"));
        assert!(!same("abc", "abd"));
        assert!(!same("abc", "abcd"));
        let mut h = HeaderMap::new();
        h.insert(header::COOKIE, HeaderValue::from_static("a=1; ossr_desktop=s3cret; b=2"));
        assert_eq!(cookie(&h).as_deref(), Some("s3cret"));
        assert_eq!(random_hex(32).unwrap().len(), 64);
    }

    #[test]
    fn links_for_the_browser() {
        let base = "https://panel.example.com";
        assert_eq!(browser_url(base, "/#/settings/github").as_deref(), Some("https://panel.example.com/#/settings/github"));
        assert_eq!(browser_url(base, "https://github.com/apps/x").as_deref(), Some("https://github.com/apps/x"));
        assert_eq!(browser_url(base, "//evil.example"), None);
        assert_eq!(browser_url(base, "file:///C:/Windows"), None);
        assert_eq!(browser_url(base, "javascript:alert(1)"), None);
    }

    /// A fake panel behind the proxy: the dashboard and its API work with the cookie, and nothing
    /// works without it, from another Host, or with the token leaking to the page.
    #[tokio::test]
    async fn proxies_only_for_the_app_window() {
        use axum::routing::get;
        let panel = Router::new()
            .route("/api/me", get(|h: HeaderMap| async move { format!("auth={}", h.get("authorization").and_then(|v| v.to_str().ok()).unwrap_or("")) }))
            .route("/api/stream", get(|| async { ([(header::CONTENT_TYPE, "text/event-stream")], "data: 1\n\n") }));
        let l = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let panel_url = format!("http://{}", l.local_addr().unwrap());
        tokio::spawn(async move { axum::serve(l, panel).await.unwrap() });

        let proxies = Proxies::default();
        let backs = Arc::new(std::sync::atomic::AtomicUsize::new(0));
        let counter = backs.clone();
        let on_back: OnBack = Arc::new(move || {
            counter.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
        });
        let open = proxies.open("srv", &panel_url, "ossr_tok", on_back.clone()).await.unwrap();
        assert_eq!(open, proxies.open("srv", &panel_url, "ossr_tok", on_back).await.unwrap(), "one proxy per server");
        let origin = open.split("/__ossr").next().unwrap().to_string();
        let c = reqwest::Client::builder().redirect(reqwest::redirect::Policy::none()).build().unwrap();

        assert_eq!(c.get(format!("{origin}/api/me")).send().await.unwrap().status(), 403, "no cookie");
        assert_eq!(c.get(format!("{origin}/__ossr/open?k=wrong")).send().await.unwrap().status(), 403);
        let res = c.get(&open).send().await.unwrap();
        assert_eq!(res.status(), 303);
        let set = res.headers()[header::SET_COOKIE].to_str().unwrap().to_string();
        assert!(set.contains("HttpOnly") && set.contains("SameSite=Strict"), "{set}");
        let jar = set.split(';').next().unwrap().to_string();

        let me = c.get(format!("{origin}/api/me")).header(header::COOKIE, &jar).send().await.unwrap().text().await.unwrap();
        assert_eq!(me, "auth=Bearer ossr_tok", "the proxy adds the token");
        let page = c.get(format!("{origin}/")).header(header::COOKIE, &jar).send().await.unwrap();
        assert!(page.headers()[header::CONTENT_SECURITY_POLICY].to_str().unwrap().contains("default-src 'self'"));
        assert!(!page.text().await.unwrap().contains("ossr_tok"), "the token never reaches the page");
        let sse = c.get(format!("{origin}/api/stream")).header(header::COOKIE, &jar).send().await.unwrap();
        assert_eq!(sse.headers()[header::CONTENT_TYPE], "text/event-stream");
        assert_eq!(sse.text().await.unwrap(), "data: 1\n\n");

        assert_eq!(c.post(format!("{origin}/__ossr/back")).send().await.unwrap().status(), 403, "back needs the cookie");
        assert_eq!(backs.load(std::sync::atomic::Ordering::SeqCst), 0);
        let back = c.post(format!("{origin}/__ossr/back")).header(header::COOKIE, &jar).send().await.unwrap();
        assert_eq!(back.status(), 204);
        assert_eq!(backs.load(std::sync::atomic::Ordering::SeqCst), 1, "back goes to the app");

        let rebound = c.get(format!("{origin}/api/me")).header(header::COOKIE, &jar).header(header::HOST, "evil.example").send().await.unwrap();
        assert_eq!(rebound.status(), 403, "DNS rebinding: another Host is refused");

        proxies.close("srv");
        tokio::time::sleep(Duration::from_millis(100)).await;
        assert!(c.get(format!("{origin}/api/me")).header(header::COOKIE, &jar).send().await.is_err(), "closed");
    }
}
