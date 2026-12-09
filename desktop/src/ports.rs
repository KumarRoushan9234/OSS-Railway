// Local connections: a port on this computer (127.0.0.1 only) that reaches one service's private
// port on the server, so a database client or a browser here can use a service that isn't public.
// Each connection to the local port becomes one upgraded HTTPS request to the panel
// (GET /api/services/<id>/connect, Upgrade: ossr-tcp), signed with the server's token.
use serde::Serialize;
use std::collections::HashMap;
use tokio::net::{TcpListener, TcpStream};

#[derive(Serialize, Clone)]
pub struct LocalPort {
    pub service: i64,
    pub address: String,
}

struct Open {
    port: LocalPort,
    task: tauri::async_runtime::JoinHandle<()>,
}

#[derive(Default)]
pub struct Ports(std::sync::Mutex<HashMap<i64, Open>>);

impl Drop for Ports {
    fn drop(&mut self) {
        for (_, o) in self.0.lock().unwrap().drain() {
            o.task.abort();
        }
    }
}

#[derive(Clone)]
pub struct Target {
    pub base: String,
    pub token: String,
    pub client: reqwest::Client,
}

impl Target {
    /// One upgraded connection to the service; the panel's error message if it refuses.
    async fn dial(&self, service: i64) -> Result<reqwest::Upgraded, String> {
        let res = self
            .client
            .get(format!("{}/api/services/{service}/connect", self.base))
            .bearer_auth(&self.token)
            .header("Connection", "Upgrade")
            .header("Upgrade", "ossr-tcp")
            .send()
            .await
            .map_err(|e| format!("could not reach the server: {e}"))?;
        if res.status() != reqwest::StatusCode::SWITCHING_PROTOCOLS {
            let status = res.status();
            let body: serde_json::Value = res.json().await.unwrap_or_default();
            return Err(body["error"].as_str().map(String::from).unwrap_or_else(|| format!("the server answered {status}; update it to 0.7 or later")));
        }
        res.upgrade().await.map_err(|e| e.to_string())
    }
}

impl Ports {
    pub fn list(&self) -> Vec<LocalPort> {
        let mut v: Vec<LocalPort> = self.0.lock().unwrap().values().map(|o| o.port.clone()).collect();
        v.sort_by_key(|p| p.service);
        v
    }

    /// Opens a local port for `service`: the same number as on the server when it's free (5432 for
    /// Postgres), otherwise any free one. The first connection is tried right away, so a stopped
    /// service or a read-only token is reported here rather than in the database client.
    pub async fn open(&self, t: Target, service: i64, preferred: u16) -> Result<LocalPort, String> {
        if let Some(o) = self.0.lock().unwrap().get(&service) {
            return Ok(o.port.clone());
        }
        drop(t.dial(service).await?);
        let listener = match TcpListener::bind(("127.0.0.1", preferred)).await {
            Ok(l) if preferred != 0 => l,
            _ => TcpListener::bind("127.0.0.1:0").await.map_err(|e| e.to_string())?,
        };
        let address = listener.local_addr().map_err(|e| e.to_string())?.to_string();
        let port = LocalPort { service, address };
        let task = tauri::async_runtime::spawn(async move {
            while let Ok((stream, _)) = listener.accept().await {
                let t = t.clone();
                tauri::async_runtime::spawn(carry(t, service, stream));
            }
        });
        let mut map = self.0.lock().unwrap();
        if let Some(o) = map.get(&service) {
            task.abort(); // opened twice at once: keep the first
            return Ok(o.port.clone());
        }
        map.insert(service, Open { port: port.clone(), task });
        Ok(port)
    }

    pub fn close(&self, service: i64) {
        if let Some(o) = self.0.lock().unwrap().remove(&service) {
            o.task.abort();
        }
    }
}

async fn carry(t: Target, service: i64, mut local: TcpStream) {
    if let Ok(mut remote) = t.dial(service).await {
        let _ = tokio::io::copy_bidirectional(&mut local, &mut remote).await;
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    /// A fake panel that upgrades /connect for service 1 and echoes, and refuses service 2.
    async fn fake_panel() -> String {
        let l = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", l.local_addr().unwrap());
        tokio::spawn(async move {
            while let Ok((mut s, _)) = l.accept().await {
                tokio::spawn(async move {
                    let mut head = Vec::new();
                    let mut b = [0u8; 1];
                    while !head.ends_with(b"\r\n\r\n") {
                        if s.read(&mut b).await.unwrap_or(0) == 0 { return; }
                        head.push(b[0]);
                    }
                    let head = String::from_utf8_lossy(&head).to_lowercase();
                    assert!(head.contains("authorization: bearer ossr_tok") && head.contains("upgrade: ossr-tcp"), "{head}");
                    if head.starts_with("get /api/services/1/connect") {
                        s.write_all(b"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: ossr-tcp\r\n\r\n").await.unwrap();
                        let (mut r, mut w) = s.split();
                        let _ = tokio::io::copy(&mut r, &mut w).await;
                    } else {
                        let body = r#"{"error":"db is not accepting connections on port 5432"}"#;
                        let _ = s.write_all(format!("HTTP/1.1 502 Bad Gateway\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n{body}", body.len()).as_bytes()).await;
                    }
                });
            }
        });
        url
    }

    #[tokio::test]
    async fn local_port_reaches_the_service() {
        let t = Target { base: fake_panel().await, token: "ossr_tok".into(), client: reqwest::Client::builder().http1_only().build().unwrap() };
        let ports = Ports::default();
        let err = ports.open(t.clone(), 2, 0).await.err().unwrap();
        assert!(err.contains("not accepting connections"), "{err}");
        assert!(ports.list().is_empty(), "nothing opened when the service refuses");

        let p = ports.open(t.clone(), 1, 0).await.unwrap();
        assert!(p.address.starts_with("127.0.0.1:"), "{}", p.address);
        assert_eq!(ports.open(t, 1, 0).await.unwrap().address, p.address, "one port per service");
        let mut c = TcpStream::connect(&p.address).await.unwrap();
        c.write_all(b"PING").await.unwrap();
        let mut got = [0u8; 4];
        tokio::time::timeout(std::time::Duration::from_secs(5), c.read_exact(&mut got)).await.unwrap().unwrap();
        assert_eq!(&got, b"PING");

        ports.close(1);
        tokio::time::sleep(std::time::Duration::from_millis(100)).await;
        assert!(ports.list().is_empty());
        assert!(TcpStream::connect(&p.address).await.is_err(), "closed");
    }
}
