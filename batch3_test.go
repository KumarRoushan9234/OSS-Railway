package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const sampleCompose = `
services:
  web:
    image: ghcr.io/acme/web:1.2
    ports: ["8080:3000"]
    environment:
      DATABASE_URL: postgres://app:secret@db:5432/app
      EMPTY:
      TAG: ${TAG}
    depends_on: [db, cache]
  db:
    image: postgres:16
    environment:
      - POSTGRES_PASSWORD=secret
      - POSTGRES_DB=app
    volumes:
      - pgdata:/var/lib/postgresql/data
      - ./init:/docker-entrypoint-initdb.d
  cache:
    image: redis:7
    command: redis-server --appendonly yes
    expose: ["6379"]
  worker_one:
    build: ./worker
  bad:
    image: "app:${VERSION}"
volumes:
  pgdata:
`

func TestComposePlan(t *testing.T) {
	plan, err := planCompose(sampleCompose, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]plannedService{}
	for _, s := range plan.Services {
		by[s.Name] = s
	}
	web, db, cache := by["web"], by["db"], by["cache"]
	if len(plan.Services) != 3 || web.Port != 3000 || cache.Port != 6379 || db.Port != 0 {
		t.Fatalf("services and ports: %+v", plan.Services)
	}
	if web.Env["DATABASE_URL"] != "postgres://app:secret@db:5432/app" || db.Env["POSTGRES_DB"] != "app" || len(web.Env) != 2 {
		t.Errorf("variables: %v %v", web.Env, db.Env)
	}
	if db.Volume != "/var/lib/postgresql/data" || strings.Join(web.After, ",") != "db,cache" {
		t.Errorf("volume %q, after %v", db.Volume, web.After)
	}
	notes := strings.Join(append(append(web.Notes, db.Notes...), cache.Notes...), "\n")
	for _, want := range []string{"EMPTY has no value", "TAG uses a ${…} variable", "host folder ./init is not copied", "only /var/lib/postgresql/data is kept", "command and entrypoint are not used"} {
		if !strings.Contains(notes, want) {
			t.Errorf("missing note %q in:\n%s", want, notes)
		}
	}
	skipped := map[string]string{}
	for _, s := range plan.Skipped {
		skipped[s.Name] = s.Reason
	}
	if !strings.Contains(skipped["worker_one"], "built from source") || !strings.Contains(skipped["bad"], "unsupported characters") {
		t.Errorf("skipped: %v", skipped)
	}
	order := []string{}
	for _, s := range orderServices(plan.Services) {
		order = append(order, s.Name)
	}
	if strings.Join(order, ",") != "cache,db,web" {
		t.Errorf("order: %v", order)
	}

	plan, _ = planCompose(sampleCompose, func(n string) string {
		if n == "db" {
			return "a service named db already exists"
		}
		return ""
	})
	for _, s := range plan.Services {
		if s.Name == "web" && strings.Join(s.After, ",") != "cache" {
			t.Errorf("a skipped dependency must not block the order: %v", s.After)
		}
	}
	for _, bad := range []string{"", "services: {}", "a: [", strings.Repeat("x", maxComposeSize+1)} {
		if _, err := planCompose(bad, func(string) string { return "" }); err == nil {
			t.Errorf("%.20q should be refused", bad)
		}
	}
	if composePort([]any{map[string]any{"target": 80, "published": 8080}}, nil) != 80 || composePort([]any{"127.0.0.1:5000:5000/tcp"}, nil) != 5000 {
		t.Error("long and ip-bound port syntax")
	}
	if networkAlias(&Service{Name: "web"}) != "web" || networkAlias(&Service{Name: "ossr-panel"}) != "" {
		t.Error("network alias must never take a name the panel uses")
	}
}

func TestComposeImportAPI(t *testing.T) {
	ts := newTestServer(t)
	code, out := ts.call("ossr_full", "POST", "/api/compose", `{"yaml":`+jsonString(sampleCompose)+`}`)
	var n int
	ts.a.db.QueryRow(`SELECT COUNT(*) FROM services`).Scan(&n)
	if code != 200 || n != 0 || !strings.Contains(out, `"skipped"`) {
		t.Fatalf("a plan creates nothing: %d %s", code, out)
	}
	if code, _ := ts.call("ossr_read", "POST", "/api/compose", `{"yaml":`+jsonString(sampleCompose)+`,"create":true}`); code != 403 {
		t.Error("a read-only token imported")
	}
	code, out = ts.call("ossr_full", "POST", "/api/compose", `{"yaml":`+jsonString(sampleCompose)+`,"create":true}`)
	if code != 200 {
		t.Fatalf("create: %d %s", code, out)
	}
	web, err := ts.a.serviceByName("web")
	if err != nil || web.Source != "image" || web.Image != "ghcr.io/acme/web:1.2" || web.Port != 3000 {
		t.Fatalf("web: %+v %v", web, err)
	}
	env, _ := ts.a.env(web.ID)
	if env["DATABASE_URL"] == "" {
		t.Error("variables were not saved")
	}
	if code, out := ts.call("ossr_full", "POST", "/api/compose", `{"yaml":`+jsonString(sampleCompose)+`,"create":true}`); code != 400 || !strings.Contains(out, "nothing to create") {
		t.Errorf("a second import must not duplicate: %d %s", code, out)
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestTeamRoles(t *testing.T) {
	ts := newTestServer(t) // user 1 is the admin, with session "sess"
	a := ts.a
	a.db.Exec(`INSERT INTO users(id, email, pass_hash, role, created) VALUES(2, 'm@b.c', 'x', 'member', 0), (3, 'v@b.c', 'x', 'viewer', 0)`)
	a.db.Exec(`INSERT INTO sessions(token_hash, user_id, expires) VALUES(?, 2, ?), (?, 3, ?)`, sha256Hex("msess"), now()+3600, sha256Hex("vsess"), now()+3600)
	a.db.Exec(`INSERT INTO api_tokens(name, token_hash, scope, created, user_id) VALUES('vf', ?, 'full', 0, 3), ('mf', ?, 'full', 0, 2)`, sha256Hex("ossr_viewerfull"), sha256Hex("ossr_memberfull"))
	as := func(sess, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, ts.url+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
		req.Header.Set("X-OSSR", "1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := res.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return res.StatusCode, b.String()
	}
	a.db.Exec(`INSERT INTO services(id, name, source, created) VALUES(9, 'web', 'git', 0)`)
	a.setEnv(9, map[string]string{"SECRET": "hunter2"})

	for _, c := range []struct {
		sess, method, path, body string
		want                     int
	}{
		{"msess", "PATCH", "/api/services/9", `{"cpu":1}`, 200},
		{"vsess", "PATCH", "/api/services/9", `{"cpu":1}`, 403},
		{"vsess", "GET", "/api/services/9", ``, 200},
		{"msess", "PUT", "/api/settings", `{"base_domain":"x.io"}`, 403},
		{"msess", "GET", "/api/team", ``, 403},
		{"msess", "POST", "/api/panel/update", ``, 403},
		{"msess", "GET", "/api/audit", ``, 403},
		{"vsess", "POST", "/api/password", `{}`, 401}, // own account: reaches the password check
		{"sess", "GET", "/api/team", ``, 200},
	} {
		if code, out := as(c.sess, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s %s: %d %s", c.sess, c.method, c.path, code, out)
		}
	}
	if _, out := as("vsess", "GET", "/api/services/9/env", ""); strings.Contains(out, "hunter2") {
		t.Error("a viewer must not see secret values")
	}
	if _, out := as("msess", "GET", "/api/services/9/env", ""); !strings.Contains(out, "hunter2") {
		t.Error("a member sees values")
	}
	if code, _ := ts.call("ossr_viewerfull", "PATCH", "/api/services/9", `{"cpu":2}`); code != 403 {
		t.Error("a viewer's token must be read-only even if made as full")
	}
	if code, _ := ts.call("ossr_memberfull", "PATCH", "/api/services/9", `{"cpu":2}`); code != 200 {
		t.Error("a member's full token works")
	}
	if code, _ := as("vsess", "POST", "/api/tokens", `{"name":"x","scope":"full"}`); code != 403 {
		t.Error("a viewer created a full token")
	}
	if _, out := as("msess", "GET", "/api/tokens", ""); strings.Contains(out, `"vf"`) || !strings.Contains(out, `"mf"`) {
		t.Errorf("tokens are per account: %s", out)
	}

	// Invite, join once, and the last admin stays.
	code, out := as("sess", "POST", "/api/team/invites", `{"role":"member"}`)
	var inv struct{ Link string }
	json.Unmarshal([]byte(out), &inv)
	token := inv.Link[strings.LastIndex(inv.Link, "/")+1:]
	if code != 200 || token == "" {
		t.Fatalf("invite: %d %s", code, out)
	}
	if code, out := as("msess", "POST", "/api/team/invites", `{"role":"admin"}`); code != 403 {
		t.Errorf("a member invited: %d %s", code, out)
	}
	join := func(body string) (int, string) {
		req, _ := http.NewRequest("POST", ts.url+"/api/join", strings.NewReader(body))
		req.Header.Set("X-OSSR", "1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Set-Cookie")
	}
	if code, _ := join(`{"token":"` + token + `","email":"new@b.c","password":"short"}`); code != 400 {
		t.Error("a weak password was accepted")
	}
	if code, cookie := join(`{"token":"` + token + `","email":"new@b.c","password":"correct horse battery"}`); code != 200 || !strings.Contains(cookie, sessionCookie) {
		t.Fatalf("join: %d", code)
	}
	if a.userRole(4) != roleMember {
		t.Errorf("joined as %q", a.userRole(4))
	}
	if code, _ := join(`{"token":"` + token + `","email":"two@b.c","password":"correct horse battery"}`); code != 401 {
		t.Error("an invite link worked twice")
	}
	if code, out := as("sess", "PATCH", "/api/team/1", `{"role":"member"}`); code != 400 || !strings.Contains(out, "at least one admin") {
		t.Errorf("the last admin was demoted: %d %s", code, out)
	}
	if code, _ := as("sess", "DELETE", "/api/team/2", ""); code != 204 {
		t.Error("remove member")
	}
	if code, _ := ts.call("ossr_memberfull", "GET", "/api/services", ""); code != 401 {
		t.Error("a removed member's token still works")
	}
	if code, _ := as("msess", "GET", "/api/services", ""); code != 401 {
		t.Error("a removed member's session still works")
	}
}

func TestPullRequestPreviews(t *testing.T) {
	ts := newTestServer(t)
	a := ts.a
	a.setSecretSetting("gh_webhook_secret", "whsec")
	a.db.Exec(`INSERT INTO services(id, name, source, repo, branch, port, created) VALUES(1, 'web', 'github', 'acme/app', 'main', 3000, 0), (2, 'site', 'git', 'https://x/y', '', 0, 0)`)
	a.setEnv(1, map[string]string{"API_KEY": "production", "PREVIEW_API_KEY": "test-only"})
	if code, _ := ts.call("ossr_full", "PATCH", "/api/services/2", `{"previews":true}`); code != 400 {
		t.Error("previews need a GitHub service")
	}
	if code, out := ts.call("ossr_full", "PATCH", "/api/services/1", `{"previews":true}`); code != 200 || !strings.Contains(out, `"previews":true`) {
		t.Fatalf("turn on: %d %s", code, out)
	}
	hook := func(action string, number int, head string) int {
		body := `{"action":"` + action + `","number":` + itoa(number) + `,"pull_request":{"title":"Add login","head":{"ref":"feature/login","repo":{"full_name":"` + head + `"}},"base":{"repo":{"full_name":"acme/app"}}}}`
		mac := hmac.New(sha256.New, []byte("whsec"))
		mac.Write([]byte(body))
		req, _ := http.NewRequest("POST", ts.url+"/api/github/webhook", strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", "pull_request")
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	hook("opened", 7, "stranger/app")
	if p := a.previewOf(1, 7); p != nil {
		t.Fatal("a fork's pull request must never be built with this service's secrets")
	}
	hook("opened", 12, "acme/app")
	p := a.previewOf(1, 12)
	if p == nil || p.Name != "web-pr-12" || p.Branch != "feature/login" || p.AutoDeploy || p.Port != 3000 {
		t.Fatalf("preview: %+v", p)
	}
	if env, _ := a.env(p.ID); env["API_KEY"] != "test-only" || len(env) != 1 {
		t.Errorf("the preview gets only the PREVIEW_ variables, not the parent's: %v", env)
	}
	hook("synchronize", 12, "acme/app")
	var count int
	a.db.QueryRow(`SELECT COUNT(*) FROM services WHERE parent_id = 1`).Scan(&count)
	if count != 1 {
		t.Errorf("a push to the pull request must not make a second preview: %d", count)
	}
	if code, _ := ts.call("ossr_full", "PATCH", "/api/services/"+itoa(int(p.ID)), `{"previews":true}`); code != 400 {
		t.Error("a preview cannot have previews")
	}
	hook("closed", 12, "acme/app")
	for i := 0; i < 50 && a.previewOf(1, 12) != nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if a.previewOf(1, 12) != nil {
		t.Error("closing the pull request removes the preview")
	}
	if previewName("a-very-long-service-name-here-x", 1234) != "a-very-long-service-name-pr-1234" || len(previewName(strings.Repeat("a", 32), 99999)) > 32 {
		t.Errorf("preview names fit 32 characters: %s", previewName("a-very-long-service-name-here-x", 1234))
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
