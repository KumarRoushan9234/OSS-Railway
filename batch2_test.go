package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// testServer runs the routes with a signed-in browser session and a full and a read-only token.
type testServer struct {
	t   *testing.T
	a   *App
	url string
}

func newTestServer(t *testing.T) *testServer {
	a := testApp(t)
	a.cfg.DataDir = t.TempDir()
	os.MkdirAll(filepath.Join(a.cfg.DataDir, "backups"), 0o700)
	os.WriteFile(filepath.Join(a.cfg.DataDir, "secret.key"), []byte("key"), 0o600)
	a.db.Exec(`INSERT INTO users(id, email, pass_hash, created) VALUES(1, 'a@b.c', 'x', 0)`)
	a.db.Exec(`INSERT INTO sessions(token_hash, user_id, expires) VALUES(?, 1, ?)`, sha256Hex("sess"), now()+3600)
	a.db.Exec(`INSERT INTO api_tokens(name, token_hash, scope, created) VALUES('r', ?, 'read', 0), ('f', ?, 'full', 0)`, sha256Hex("ossr_read"), sha256Hex("ossr_full"))
	srv := httptest.NewServer(a.routes(fstest.MapFS{"index.html": {Data: []byte("ok")}}))
	t.Cleanup(srv.Close)
	return &testServer{t, a, srv.URL}
}

// call sends a request as "session" (browser) or with a token, and returns status and body.
func (ts *testServer) call(as, method, path, body string) (int, string) {
	ts.t.Helper()
	req, _ := http.NewRequest(method, ts.url+path, strings.NewReader(body))
	if as == "session" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "sess"})
		req.Header.Set("X-OSSR", "1")
	} else {
		req.Header.Set("Authorization", "Bearer "+as)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		ts.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestChannelSettingsOnlyAcceptTheServicesOwnHosts(t *testing.T) {
	for u, want := range map[string]bool{
		"https://hooks.slack.com/services/T0/B0/x": true,
		"http://hooks.slack.com/services/T0/B0/x":  false,
		"https://hooks.slack.com.evil.io/services": false,
		"https://169.254.169.254/services/x":       false,
		"https://u:p@hooks.slack.com/services/x":   false,
	} {
		if validSlackWebhook(u) != want {
			t.Errorf("slack %s: want %v", u, want)
		}
	}
	for u, want := range map[string]bool{
		"https://discord.com/api/webhooks/1/abc":    true,
		"https://discordapp.com/api/webhooks/1/abc": true,
		"https://discord.com/other/1":               false,
		"https://localhost/api/webhooks/1":          false,
	} {
		if validDiscordWebhook(u) != want {
			t.Errorf("discord %s: want %v", u, want)
		}
	}
	ts := newTestServer(t)
	for body, want := range map[string]int{
		`{"telegram_token":"123456789:AAH-abcdefghijklmnopqrstuvwxyz012345"}`: 200,
		`{"telegram_token":"not a token"}`:                                    400,
		`{"telegram_chat":"-1001234567890"}`:                                  200,
		`{"telegram_chat":"@my_channel"}`:                                     200,
		`{"telegram_chat":"x; rm"}`:                                           400,
		`{"slack_webhook":"https://example.com/hook"}`:                        400,
		`{"discord_webhook":"https://discord.com/api/webhooks/1/abc"}`:        200,
		`{"status_page":"yes"}`:                                               400,
		`{"status_title":"a\nb"}`:                                             400,
	} {
		if code, out := ts.call("session", "PUT", "/api/settings", body); code != want {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	_, out := ts.call("session", "GET", "/api/settings", "")
	if strings.Contains(out, "AAH-abc") || !strings.Contains(out, `"telegram_token_set":true`) {
		t.Errorf("secrets must never come back: %s", out)
	}
	if code, _ := ts.call("ossr_read", "PUT", "/api/settings", `{"telegram_chat":"1"}`); code != 403 {
		t.Errorf("a read token must not change alert channels: %d", code)
	}
	if code, _ := ts.call("ossr_full", "PUT", "/api/settings", `{"telegram_chat":"1"}`); code != 200 {
		t.Errorf("an admin's full token (the desktop app) changes settings: %d", code)
	}
}

func TestAlertsGoToEveryChannelAndFollowTheServiceRule(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/botBAD"):
			w.WriteHeader(401)
			w.Write([]byte(`{"ok":false,"description":"Unauthorized"}`))
		case strings.HasPrefix(r.URL.Path, "/bot"):
			got["telegram"] = body["text"].(string) + " to " + body["chat_id"].(string)
		case r.URL.Path == "/slack":
			got["slack"], _ = body["text"].(string)
		case r.URL.Path == "/discord":
			got["discord"], _ = body["content"].(string)
			w.WriteHeader(204)
		}
	}))
	defer fake.Close()
	old := telegramAPI
	telegramAPI = fake.URL
	defer func() { telegramAPI = old }()

	ts := newTestServer(t)
	a := ts.a
	a.setSecretSetting("telegram_token", "1")
	a.setSetting("telegram_chat", "42")
	a.setSecretSetting("slack_webhook", fake.URL+"/slack") // tests skip the host check by writing the setting directly
	a.setSecretSetting("discord_webhook", fake.URL+"/discord")

	code, out := ts.call("session", "POST", "/api/settings/test-alert", "")
	if code != 200 || len(got) != 3 || !strings.HasSuffix(got["telegram"], " to 42") || got["slack"] == "" || got["discord"] == "" {
		t.Fatalf("test alert: %d %s %v", code, out, got)
	}
	a.setSecretSetting("telegram_token", "BAD")
	if code, out := ts.call("session", "POST", "/api/settings/test-alert", ""); code != 502 || !strings.Contains(out, "telegram: Telegram refused the message: Unauthorized") || strings.Contains(out, "BAD") {
		t.Errorf("a failing channel is named, without its token: %d %s", code, out)
	}

	a.db.Exec(`INSERT INTO services(id, name, source, created) VALUES(7, 'web', 'git', 0)`)
	for rule, want := range map[string]map[string]bool{
		"":         {"crash": true, "crash_loop": true, "up": true},
		"failures": {"crash": false, "crash_loop": true, "down": true, "up": true},
		"off":      {"crash": false, "crash_loop": false, "down": false},
	} {
		a.db.Exec(`UPDATE services SET notify = ? WHERE id = 7`, rule)
		for kind, send := range want {
			if a.shouldSend(kind, 7) != send {
				t.Errorf("rule %q, %s: want send=%v", rule, kind, send)
			}
		}
	}
	if !a.shouldSend("disk_full", 0) {
		t.Error("server alerts are always sent")
	}
	if code, _ := ts.call("ossr_full", "PATCH", "/api/services/7", `{"notify":"sometimes"}`); code != 400 {
		t.Error("unknown rule accepted")
	}
	if code, out := ts.call("ossr_full", "PATCH", "/api/services/7", `{"notify":"all"}`); code != 200 || !strings.Contains(out, `"notify":""`) {
		t.Errorf("all: %d %s", code, out)
	}
}

func TestUptimeChecksAlertAndStatusPage(t *testing.T) {
	answer := 200
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "web.localhost" || r.URL.Path != "/health" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(answer)
	}))
	defer app.Close()
	old := uptimeDial
	uptimeDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, strings.TrimPrefix(app.URL, "http://"))
	}
	defer func() { uptimeDial = old }()

	ts := newTestServer(t)
	a := ts.a
	a.db.Exec(`INSERT INTO services(id, name, source, port, created) VALUES(1, 'web', 'git', 80, 0), (2, 'db', 'postgres', 0, 0)`)
	for body, want := range map[string]int{`{"check_path":"health"}`: 400, `{"check_path":"/a b"}`: 400, `{"check_path":"/health"}`: 200} {
		if code, out := ts.call("ossr_full", "PATCH", "/api/services/1", body); code != want {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	if code, _ := ts.call("ossr_full", "PATCH", "/api/services/2", `{"check_path":"/"}`); code != 400 {
		t.Error("a database has no public address to check")
	}
	if code, _ := ts.call("ossr_read", "PATCH", "/api/services/1", `{"check_path":""}`); code != 403 {
		t.Error("a read-only token changed the check")
	}

	ctx := context.Background()
	a.runUptimeChecks(ctx)
	answer = 503
	a.runUptimeChecks(ctx)
	a.runUptimeChecks(ctx)
	answer = 200
	a.runUptimeChecks(ctx)
	var kinds []string
	rows, _ := a.db.Query(`SELECT kind FROM alerts ORDER BY id`)
	for rows.Next() {
		var k string
		rows.Scan(&k)
		kinds = append(kinds, k)
	}
	rows.Close()
	if strings.Join(kinds, ",") != "down,up" {
		t.Errorf("one blip is not an outage; two are, and recovery is reported: %v", kinds)
	}
	_, out := ts.call("ossr_read", "GET", "/api/services/1/uptime", "")
	var st uptimeStats
	json.Unmarshal([]byte(out), &st)
	if st.Up == nil || !*st.Up || st.Day == nil || *st.Day != 50 || st.Days[uptimeDays-1] != 50 || st.Days[0] != -1 || st.URL != "http://web.localhost/health" {
		t.Errorf("stats: %s", out)
	}

	res, _ := http.Get(ts.url + "/status")
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Errorf("the status page is off until turned on: %d", res.StatusCode)
	}
	a.setSetting("status_page", "on")
	a.setSetting("status_title", "Acme <status>")
	res, _ = http.Get(ts.url + "/status")
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	html := string(page)
	if res.StatusCode != 200 || !strings.Contains(html, "Acme &lt;status&gt;") || !strings.Contains(html, ">web<") || !strings.Contains(html, "All systems up") {
		t.Errorf("status page: %d %s", res.StatusCode, html)
	}
	if strings.Contains(html, "localhost") || strings.Contains(html, ">db<") {
		t.Error("the status page must not show addresses or unchecked services")
	}
}

func TestPanelVersionsAndBackup(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.5.0", "0.6.0", true}, {"0.5.0", "v0.5.1", true}, {"0.10.0", "0.9.9", false}, {"0.5.0", "0.5.0", false}, {"", "0.6.0", false}, {"0.5.0", "latest", false}} {
		if newer(c.a, c.b) != c.want {
			t.Errorf("newer(%q, %q) should be %v", c.a, c.b, c.want)
		}
	}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"v9.8.7","name":"ignored"}`))
	}))
	defer gh.Close()
	old := releasesURL
	releasesURL = gh.URL
	defer func() { releasesURL = old }()

	ts := newTestServer(t)
	a := ts.a
	if err := a.checkLatestVersion(context.Background()); err != nil || a.setting("latest_version") != "9.8.7" {
		t.Fatalf("latest: %v %q", err, a.setting("latest_version"))
	}

	if code, _ := ts.call("ossr_read", "POST", "/api/panel/backups", ""); code != 403 {
		t.Error("a read token must not back up the panel")
	}
	if code, _ := ts.call("ossr_read", "POST", "/api/panel/update", ""); code != 403 {
		t.Error("a read token must not update the panel")
	}
	a.db.Exec(`INSERT INTO services(name, source, created) VALUES('keepme', 'git', 0)`)
	code, out := ts.call("session", "POST", "/api/panel/backups", "")
	var list []panelBackupView
	json.Unmarshal([]byte(out), &list)
	if code != 200 || len(list) != 1 || !strings.HasPrefix(list[0].File, "panel-") {
		t.Fatalf("backup: %d %s", code, out)
	}
	f, _ := os.Open(filepath.Join(a.cfg.DataDir, "backups", list[0].File))
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	names := map[string]bool{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names[h.Name] = true
		if h.Name == "ossr.db" {
			db := filepath.Join(t.TempDir(), "restored.db")
			out, _ := os.Create(db)
			io.Copy(out, tr)
			out.Close()
			restored, err := openDB(db)
			if err != nil {
				t.Fatal(err)
			}
			var n int
			restored.QueryRow(`SELECT COUNT(*) FROM services WHERE name = 'keepme'`).Scan(&n)
			restored.Close()
			if n != 1 {
				t.Error("the backup's database is missing data")
			}
		}
	}
	f.Close()
	if !names["ossr.db"] || !names["secret.key"] {
		t.Errorf("backup must hold the database and its key: %v", names)
	}
	id := list[0].ID
	path := "/api/backups/" + jsonNumber(id) + "/download"
	if code, _ := ts.call("ossr_full", "GET", path, ""); code != 403 {
		t.Errorf("a token must not download the key to every secret: %d", code)
	}
	if code, _ := ts.call("session", "GET", path, ""); code != 200 {
		t.Errorf("the dashboard downloads it: %d", code)
	}
	for range keepBackups + 2 {
		a.panelBackup("daily")
		time.Sleep(time.Millisecond)
	}
	if n := len(a.panelBackups()); n != keepBackups {
		t.Errorf("kept %d panel backups, want %d", n, keepBackups)
	}
}

func jsonNumber(n int64) string { b, _ := json.Marshal(n); return string(b) }

// The updater must start the panel exactly as the installer does, or an update would change it.
func TestUpdaterStartsThePanelLikeTheInstaller(t *testing.T) {
	raw, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	install := string(raw)
	i := strings.Index(install, "docker run -d --name ossr-panel")
	if i < 0 {
		t.Fatal("install.sh no longer starts ossr-panel with docker run")
	}
	end := strings.Index(install[i:], `"$IMAGE"`)
	for _, flag := range strings.Fields(strings.ReplaceAll(install[i:i+end], "\\\n", " ")) {
		if strings.Contains(flag, "$") || flag == "\\" {
			continue // the network, IP and image are passed in as arguments
		}
		if !strings.Contains(updaterScript, flag) {
			t.Errorf("the updater is missing %q from install.sh", flag)
		}
	}
}
