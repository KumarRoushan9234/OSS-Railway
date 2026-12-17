package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// waitIdle lets background deploys finish before the test's database closes.
func waitIdle(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		n := len(a.building)
		a.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("deploys did not finish")
}

func deploymentStatus(a *App, id int64) (status string) {
	a.db.QueryRow(`SELECT status FROM deployments WHERE id = ?`, id).Scan(&status)
	return status
}

func newToken(t *testing.T, ts *testServer, approval bool) string {
	t.Helper()
	code, body := ts.call("session", "POST", "/api/tokens", `{"name":"agent","scope":"full","approval":`+strconv.FormatBool(approval)+`}`)
	var out struct{ Token string }
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil {
		t.Fatalf("token: %d %s", code, body)
	}
	return out.Token
}

func TestAgentTokenMayOnlyReadAndAskForDeploys(t *testing.T) {
	ts := newTestServer(t)
	a := ts.a
	a.db.Exec(`INSERT INTO services(id, name, source, image, container, port, created) VALUES(1, 'web', 'image', 'nginx', 'ossr-web-1', 80, 0)`)
	agent := newToken(t, ts, true)

	if code, body := ts.call(agent, "GET", "/api/services", ""); code != 200 {
		t.Fatalf("reading: %d %s", code, body)
	}
	for _, c := range [][3]string{
		{"DELETE", "/api/services/1", ""},
		{"PATCH", "/api/services/1", `{"predeploy":"rm -rf /"}`},
		{"PUT", "/api/services/1/env", `{"A":"1"}`},
		{"POST", "/api/services/1/restart", ""},
		{"POST", "/api/services/1/cron", `{"name":"xx","schedule":"* * * * *","command":"id"}`},
		{"POST", "/api/services/1/upload", ""},
		{"PUT", "/api/settings", `{"freeze":""}`},
		{"GET", "/api/services/1/connect", ""},
	} {
		if code, body := ts.call(agent, c[0], c[1], c[2]); code != 403 {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
	}
	for _, tool := range []string{"restart", "stop", "set_env", "set_deploy_settings"} {
		if text, isErr := mcpCall(t, ts.url, agent, tool, `{"name":"web","start_command":"x"}`); !isErr || !strings.Contains(text, "only read") {
			t.Errorf("MCP %s: %v %s", tool, isErr, text)
		}
	}

	code, body := ts.call(agent, "POST", "/api/services/1/deploy", "")
	var out struct{ Deployment int64 }
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil {
		t.Fatalf("deploy: %d %s", code, body)
	}
	if got := deploymentStatus(a, out.Deployment); got != "pending" {
		t.Fatalf("an agent's deploy ran without approval: %s", got)
	}
	if code, _ := ts.call(agent, "POST", "/api/deployments/"+strconv.FormatInt(out.Deployment, 10)+"/approve", ""); code != 403 {
		t.Errorf("an agent approved its own deploy: %d", code)
	}

	// A newer request replaces the waiting one, through MCP too.
	text, isErr := mcpCall(t, ts.url, agent, "deploy", `{"name":"web"}`)
	if isErr || !strings.Contains(text, "pending") {
		t.Fatalf("MCP deploy: %v %s", isErr, text)
	}
	if got := deploymentStatus(a, out.Deployment); got != "cancelled" {
		t.Errorf("the older request is still %s", got)
	}

	var next int64
	a.db.QueryRow(`SELECT MAX(id) FROM deployments`).Scan(&next)
	a.slot() <- struct{}{} // hold the builder so the approved deploy stays queued
	if code, body := ts.call("session", "POST", "/api/deployments/"+strconv.FormatInt(next, 10)+"/approve", ""); code != 200 {
		t.Fatalf("approve: %d %s", code, body)
	}
	if got := deploymentStatus(a, next); got != "queued" {
		t.Errorf("after approval: %s", got)
	}
	if code, body := ts.call("session", "POST", "/api/deployments/"+strconv.FormatInt(next, 10)+"/cancel", ""); code != 204 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	waitIdle(t, a)
	if got := deploymentStatus(a, next); got != "cancelled" {
		t.Errorf("after cancel: %s", got)
	}
	if code, _ := ts.call("session", "POST", "/api/deployments/"+strconv.FormatInt(next, 10)+"/cancel", ""); code != 409 {
		t.Errorf("cancelling a finished deploy: %d", code)
	}
}

// A cancelled deploy frees the builder for the next one.
func TestCancelFreesTheBuilder(t *testing.T) {
	a := testApp(t)
	a.cfg.DataDir = t.TempDir()
	a.db.Exec(`INSERT INTO services(id, name, source, created) VALUES(1, 'a', 'image', 0), (2, 'b', 'image', 0)`)
	first, _ := a.service(1)
	second, _ := a.service(2)
	a.slot() <- struct{}{}
	id1, err := a.deploy(first, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.deploy(first, "again", ""); err != errDeployRunning {
		t.Errorf("a second deploy of the same service: %v", err)
	}
	id2, _ := a.deploy(second, "test", "")
	if err := a.cancelDeployment(id1); err != nil {
		t.Fatal(err)
	}
	if err := a.cancelDeployment(id2); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a)
	if deploymentStatus(a, id1) != "cancelled" || deploymentStatus(a, id2) != "cancelled" {
		t.Errorf("statuses %s, %s", deploymentStatus(a, id1), deploymentStatus(a, id2))
	}
}

func TestFreezeWindows(t *testing.T) {
	ws, err := parseFreeze("Fri 18:00 - Mon 09:00, wed 12:00-wed 13:00")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, hour, min int) time.Time { // 2026-12-13 is a Sunday
		return time.Date(2026, 12, 13+day, hour, min, 0, 0, time.UTC)
	}
	for _, c := range []struct {
		t    time.Time
		want bool
	}{
		{at(0, 12, 0), true}, {at(1, 8, 59), true}, {at(1, 9, 0), false}, {at(5, 17, 59), false},
		{at(5, 18, 0), true}, {at(6, 3, 0), true}, {at(3, 12, 30), true}, {at(3, 13, 0), false},
	} {
		if got := inWindows(ws, c.t); got != c.want {
			t.Errorf("%s: frozen %v", c.t.Format("Mon 15:04"), got)
		}
	}
	for _, bad := range []string{"Fri 18:00", "Fri 25:00 - Mon 09:00", "Fri 18:00 - Fri 18:00", "always"} {
		if _, err := parseFreeze(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}

	a := testApp(t)
	// A window that is certainly open now.
	now := time.Now()
	a.setSetting("freeze", strings.ToLower(now.Add(-time.Hour).Format("Mon 15:04")+" - "+now.Add(time.Hour).Format("Mon 15:04")))
	running := &Service{ID: 1, Name: "web", Source: "image", Container: "c"}
	for name, c := range map[string]struct {
		s    *Service
		by   requester
		held bool
	}{
		"a push":            {running, requester{}, true},
		"an admin clicking": {running, requester{adminBrowser: true}, false},
		"nothing running":   {&Service{Source: "image"}, requester{}, false},
		"a database":        {&Service{Source: "redis", Container: "c"}, requester{}, false},
	} {
		if got := a.holdReason(c.s, c.by) != ""; got != c.held {
			t.Errorf("%s: held %v", name, got)
		}
	}
}

func TestProjectsKeepServicesApart(t *testing.T) {
	ts := newTestServer(t)
	a := ts.a
	a.db.Exec(`INSERT INTO services(id, name, source, image, port, check_path, predeploy, created) VALUES(1, 'db', 'postgres', '', 0, '', '', 0), (2, 'web', 'image', 'nginx', 80, '/health', 'migrate', 0)`)
	a.setEnv(1, dbTemplates["postgres"].vars("ossr-db", "original"))
	a.setEnv(2, map[string]string{"DATABASE_URL": "${{db.DATABASE_URL}}", "MODE": "live"})

	code, body := ts.call("session", "POST", "/api/projects", `{"name":"shop"}`)
	var out struct{ ID int64 }
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil {
		t.Fatalf("create: %d %s", code, body)
	}
	if a.network(0) != a.cfg.Network || a.network(out.ID) == a.network(0) || a.routeNetwork(out.ID) == a.network(out.ID) {
		t.Errorf("networks: %s %s", a.network(out.ID), a.routeNetwork(out.ID))
	}
	// Moving one end of a ${{…}} link would break it.
	for _, id := range []string{"1", "2"} {
		if code, body := ts.call("session", "PATCH", "/api/services/"+id, `{"project_id":`+strconv.FormatInt(out.ID, 10)+`}`); code != 409 {
			t.Errorf("moving %s: %d %s", id, code, body)
		}
	}
	// A variable can't reach into another project.
	a.db.Exec(`INSERT INTO services(id, name, source, image, project_id, created) VALUES(3, 'other', 'image', 'nginx', ?, 0)`, out.ID)
	if code, body := ts.call("session", "PUT", "/api/services/3/env", `{"U":"${{db.DATABASE_URL}}"}`); code != 400 {
		t.Errorf("reference across projects: %d %s", code, body)
	}

	created, id, err := a.copyProject(0, "staging")
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 2 {
		t.Fatalf("copied %d services", len(created))
	}
	web, err := a.serviceByName("web-staging")
	if err != nil || web.ProjectID != id || web.CheckPath != "/health" || web.Predeploy != "migrate" {
		t.Fatalf("copy: %+v %v", web, err)
	}
	vars, _ := a.env(web.ID)
	if vars["DATABASE_URL"] != "${{db-staging.DATABASE_URL}}" || vars["MODE"] != "live" {
		t.Errorf("variables: %v", vars)
	}
	db, _ := a.serviceByName("db-staging")
	dbVars, _ := a.env(db.ID)
	if dbVars["POSTGRES_PASSWORD"] == "original" || dbVars["PGHOST"] != "ossr-db-staging" {
		t.Errorf("the copied database reuses the original's secrets: %v", dbVars["PGHOST"])
	}
	resolved, err := a.resolvedEnv(web)
	if err != nil || !strings.Contains(resolved["DATABASE_URL"], "ossr-db-staging") {
		t.Errorf("resolved: %v %v", resolved["DATABASE_URL"], err)
	}
	if code, _ := ts.call("session", "DELETE", "/api/projects/"+strconv.FormatInt(id, 10), ""); code != 409 {
		t.Errorf("a project with services was deleted: %d", code)
	}
}

func TestHealthCheckCommandsAndRouting(t *testing.T) {
	var host string
	status := 503
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host = r.Host
		w.WriteHeader(status)
	}))
	defer app.Close()
	if err := probeHTTP(context.Background(), app.URL+"/health", "web.example.com"); err == nil || host != "web.example.com" {
		t.Errorf("an error page passed the health check (host %q): %v", host, err)
	}
	for _, status = range []int{200, 302} {
		if err := probeHTTP(context.Background(), app.URL, "h"); err != nil {
			t.Errorf("%d: %v", status, err)
		}
	}

	a := &App{cfg: Config{Network: "ossr"}}
	c := a.appContainer(&Service{Name: "web", StartCmd: "node server.js", ProjectID: 4}, 1, "c", "img", nil)
	if !slices.Equal(c.Entrypoint, []string{"sh", "-c"}) || !slices.Equal(c.Cmd, []string{"node server.js"}) || c.Network != "ossr-p4" {
		t.Errorf("start command: %v %v %s", c.Entrypoint, c.Cmd, c.Network)
	}

	s := &Service{Name: "web", Container: "ossr-web-2", Port: 3000}
	if got := routeUpstream(s, []string{"web", "web.route"}); got != "web.route:3000" {
		t.Errorf("upstream %s", got)
	}
}

func TestRegistryLoginNeverShowsAndCleansUp(t *testing.T) {
	ts := newTestServer(t)
	a := ts.a
	if code, body := ts.call("session", "POST", "/api/registries", `{"host":"ghcr.io","username":"me","password":"s3cret"}`); code != 200 || strings.Contains(body, "s3cret") {
		t.Fatalf("save: %d %s", code, body)
	}
	ts.call("session", "POST", "/api/registries", `{"host":"","username":"me","password":"hubpw"}`)
	for _, bad := range []string{`{"host":"https://ghcr.io","username":"a","password":"b"}`, `{"host":"ghcr.io","username":"","password":"b"}`} {
		if code, _ := ts.call("session", "POST", "/api/registries", bad); code != 400 {
			t.Errorf("accepted %s", bad)
		}
	}
	var stored string
	a.db.QueryRow(`SELECT password FROM registries WHERE host = 'ghcr.io'`).Scan(&stored)
	if strings.Contains(stored, "s3cret") {
		t.Error("the password is stored in clear")
	}
	args, done, err := a.registryArgs()
	if err != nil || len(args) != 2 || args[0] != "--config" {
		t.Fatalf("args %v %v", args, err)
	}
	var cfg struct {
		Auths map[string]struct{ Auth string }
	}
	b, _ := os.ReadFile(filepath.Join(args[1], "config.json"))
	json.Unmarshal(b, &cfg)
	if got, _ := base64.StdEncoding.DecodeString(cfg.Auths["ghcr.io"].Auth); string(got) != "me:s3cret" {
		t.Errorf("auth %q", got)
	}
	if _, ok := cfg.Auths["https://index.docker.io/v1/"]; !ok {
		t.Errorf("Docker Hub login missing: %v", cfg.Auths)
	}
	done()
	if _, err := os.Stat(args[1]); !os.IsNotExist(err) {
		t.Error("the login file stayed on disk")
	}
}

func tarGz(entries ...tar.Header) *bytes.Buffer {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h.Mode = 0o644
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		tw.WriteHeader(&h)
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	gz.Close()
	return &b
}

func TestUnpackStaysInsideTheFolder(t *testing.T) {
	for _, name := range []string{"../out", "/etc/passwd", "a/../../out"} {
		dir := filepath.Join(t.TempDir(), "d")
		if err := unpack(tarGz(tar.Header{Name: name, Typeflag: tar.TypeReg}), dir); err == nil {
			t.Errorf("%q was written", name)
		}
	}
	dir := filepath.Join(t.TempDir(), "d")
	err := unpack(tarGz(
		tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc"},
		tar.Header{Name: "src/a.js", Typeflag: tar.TypeReg},
	), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "link")); !os.IsNotExist(err) {
		t.Error("a link was created")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "src", "a.js")); string(b) != "x" {
		t.Errorf("file %q", b)
	}
}

// The CLI's archive, unpacked by the panel.
func TestUploadFromTheCLI(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	src := t.TempDir()
	deep := strings.Repeat("folder-name/", 12) + "file.txt" // longer than one tar name field
	os.MkdirAll(filepath.Join(src, filepath.Dir(filepath.FromSlash(deep))), 0o755)
	os.WriteFile(filepath.Join(src, filepath.FromSlash(deep)), []byte("deep"), 0o644)
	os.WriteFile(filepath.Join(src, "index.js"), []byte("console.log(1)"), 0o644)
	os.WriteFile(filepath.Join(src, ".env"), []byte("SECRET=1"), 0o644)
	cli, _ := filepath.Abs("npm/bin/up.js")
	out, err := exec.Command("node", "-e", `process.stdout.write(require(process.argv[1]).pack(process.argv[2]).data)`, cli, src).Output()
	if err != nil {
		t.Fatal(err)
	}

	ts := newTestServer(t)
	a := ts.a
	a.slot() <- struct{}{} // don't build here
	code, body := ts.call("session", "POST", "/api/services", `{"name":"folder","source":"upload"}`)
	var s struct{ ID int64 }
	if code != 200 || json.Unmarshal([]byte(body), &s) != nil {
		t.Fatalf("create: %d %s", code, body)
	}
	id := strconv.FormatInt(s.ID, 10)
	code, body = ts.call("session", "POST", "/api/services/"+id+"/upload", string(out))
	if code != 200 {
		t.Fatalf("upload: %d %s", code, body)
	}
	dir := filepath.Join(t.TempDir(), "u")
	if err := a.unpackUpload(s.ID, dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(deep))); string(b) != "deep" {
		t.Errorf("long path lost: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Error(".env was sent")
	}
	if code, _ := ts.call("session", "POST", "/api/services/"+id+"/upload", "not an archive"); code != 409 {
		t.Errorf("a second upload while one deploys: %d", code)
	}
	var dep int64
	a.db.QueryRow(`SELECT MAX(id) FROM deployments`).Scan(&dep)
	a.cancelDeployment(dep)
	waitIdle(t, a)
	if code, _ := ts.call("session", "POST", "/api/services/"+id+"/upload", "not an archive"); code != 400 {
		t.Errorf("garbage accepted: %d", code)
	}
}

// A fake daemon that upgrades the exec connection and echoes what it is sent.
func TestTerminalCarriesInputAndOutput(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/exec") && strings.HasPrefix(r.URL.Path, "/containers/"):
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"Id":"e1"}`)
		case r.URL.Path == "/exec/e1/start":
			io.Copy(io.Discard, r.Body)
			conn, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			buf.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n$ ")
			buf.Flush()
			sc := bufio.NewScanner(buf)
			for sc.Scan() {
				if sc.Text() == "exit" {
					return
				}
				buf.WriteString("you said " + sc.Text() + "\n")
				buf.Flush()
			}
		}
	}))
	defer daemon.Close()
	a := &App{eng: &engine{client: daemon.Client(), base: daemon.URL}}
	id, err := a.openTerminal(context.Background(), 1, "c")
	if err != nil {
		t.Fatal(err)
	}
	if a.terminal(id, 2) != nil {
		t.Error("another user can use the terminal")
	}
	term := a.terminal(id, 1)
	io.WriteString(term.conn, "hello\nexit\n")
	var got strings.Builder
	timeout := time.After(10 * time.Second)
	for open := true; open; {
		select {
		case b, ok := <-term.out:
			open = ok
			got.Write(b)
		case <-timeout:
			t.Fatalf("no end; got %q", got.String())
		}
	}
	if got.String() != "$ you said hello\n" {
		t.Errorf("output %q", got.String())
	}
	a.closeTerminal(id)
	if a.terminal(id, 1) != nil {
		t.Error("still open")
	}
}

func TestTerminalNeedsAnAdminBrowser(t *testing.T) {
	ts := newTestServer(t)
	ts.a.db.Exec(`INSERT INTO services(id, name, source, created) VALUES(1, 'web', 'image', 0)`)
	full := newToken(t, ts, false)
	if code, _ := ts.call(full, "POST", "/api/services/1/terminal", ""); code != 401 {
		t.Errorf("a token opened a shell: %d", code)
	}
	ts.a.db.Exec(`UPDATE users SET role = 'member' WHERE id = 1`)
	if code, _ := ts.call("session", "POST", "/api/services/1/terminal", ""); code != 403 {
		t.Errorf("a member opened a shell: %d", code)
	}
}

func TestPreviewDoesNotRunMigrations(t *testing.T) {
	a := testApp(t)
	a.db.Exec(`INSERT INTO services(id, name, source, repo, predeploy, check_path, created) VALUES(1, 'web', 'github', 'o/r', 'migrate', '/h', 0)`)
	parent, _ := a.service(1)
	p, err := a.createPreview(parent, 4, "feature")
	if err != nil {
		t.Fatal(err)
	}
	if p.Predeploy != "" || p.CheckPath != "/h" {
		t.Errorf("preview: predeploy %q, check %q", p.Predeploy, p.CheckPath)
	}
}

// The real docker CLI, pointed at a fake daemon: a pull must carry the saved login for that
// registry, and no login for any other.
func TestPullSignsInToTheRegistry(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is not installed")
	}
	var header string
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		if strings.HasSuffix(r.URL.Path, "/images/create") {
			header = r.Header.Get("X-Registry-Auth")
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"status":"done"}`)
		}
	}))
	defer daemon.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(daemon.URL, "http://"))
	t.Setenv("DOCKER_CONTEXT", "")

	a := testApp(t)
	a.cfg.DataDir = t.TempDir()
	enc, _ := a.encrypt("test-only-pass")
	a.db.Exec(`INSERT INTO registries(host, username, password) VALUES('registry.example.com', 'robot', ?)`, enc)
	login := func(image string) string {
		header = ""
		var out strings.Builder
		if err := a.pull(context.Background(), image, &out); err != nil {
			t.Fatalf("%s: %v %s", image, err, out.String())
		}
		b, _ := base64.URLEncoding.DecodeString(header)
		return string(b)
	}
	if got := login("registry.example.com/team/app:1"); !strings.Contains(got, `"robot"`) || !strings.Contains(got, "test-only-pass") {
		t.Errorf("the registry's login was not sent: %q", got)
	}
	if got := login("other.example.net/team/app:1"); strings.Contains(got, "test-only-pass") {
		t.Errorf("the password went to another registry: %q", got)
	}
}

func TestRestoreTestsRunOncePerWeekOnSunday(t *testing.T) {
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) } // the 13th is a Sunday
	week, due := restoreTestDue(at(13, 3), "")
	if due {
		t.Error("it started before the daily backup")
	}
	week, due = restoreTestDue(at(13, 4), "")
	if !due {
		t.Fatal("it did not start on Sunday morning")
	}
	if _, again := restoreTestDue(at(13, 9), week); again {
		t.Error("it started twice in one week")
	}
	if _, midweek := restoreTestDue(at(16, 12), ""); midweek {
		t.Error("it started on a Wednesday")
	}
	if _, next := restoreTestDue(at(20, 5), week); !next {
		t.Error("it skipped the following Sunday")
	}
}
