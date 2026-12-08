package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestExpandTemplateValue(t *testing.T) {
	if got := expandTemplateValue("{{db.PGHOST}}:5432", "git", "git.example.com"); got != "${{git-db.PGHOST}}:5432" {
		t.Errorf("reference: %s", got)
	}
	if got := expandTemplateValue("{{url}}/", "n8n", "n8n.1-2-3-4.sslip.io"); got != "https://n8n.1-2-3-4.sslip.io/" {
		t.Errorf("url: %s", got)
	}
	a, b := expandTemplateValue("{{secret}}", "x", "h"), expandTemplateValue("{{secret}}", "x", "h")
	if len(a) < 32 || a == b || strings.Contains(a, "{{") {
		t.Errorf("secrets must be new random values: %q %q", a, b)
	}
	if expandTemplateValue("plain {{nope}}", "x", "h") != "plain {{nope}}" {
		t.Error("unknown placeholders stay as they are")
	}
	// Every template is valid: names fit the rules, sources and volumes are allowed, references point at its own database.
	for _, tp := range appTemplates {
		hasDB := false
		for _, s := range tp.Services {
			in := serviceInput{Name: tplName(tp.ID, s.Suffix), Source: s.Source, Image: s.Image, Port: s.Port, Volume: s.Volume}
			if err := in.validate(); err != nil {
				t.Errorf("%s/%s: %v", tp.ID, s.Suffix, err)
			}
			hasDB = hasDB || s.Suffix == "db"
			for k, v := range s.Env {
				if strings.Contains(v, "{{db.") && !hasDB {
					t.Errorf("%s: %s refers to a database the template does not create", tp.ID, k)
				}
			}
		}
	}
}

func TestTemplateAPI(t *testing.T) {
	a := testApp(t)
	a.cfg.PublicIP = "1.2.3.4"
	a.db.Exec(`INSERT INTO users(id, email, pass_hash, created) VALUES(1, 'a@b.c', 'x', 0)`)
	a.db.Exec(`INSERT INTO api_tokens(name, token_hash, scope, created) VALUES('r', ?, 'read', 0), ('f', ?, 'full', 0)`, sha256Hex("ossr_read"), sha256Hex("ossr_full"))
	srv := httptest.NewServer(a.routes(fstest.MapFS{"index.html": {Data: []byte("ok")}}))
	defer srv.Close()
	call := func(token, method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := call("ossr_read", "GET", "/api/templates", ""); code != 200 || !strings.Contains(body, `"id":"gitea"`) || strings.Contains(body, "GITEA__") {
		t.Errorf("list (variables are not sent): %d %s", code, body)
	}
	if code, _ := call("ossr_read", "POST", "/api/templates/umami", `{"name":"stats"}`); code != 403 {
		t.Errorf("read-only token: %d", code)
	}
	if code, _ := call("ossr_full", "POST", "/api/templates/nope", `{}`); code != 404 {
		t.Errorf("unknown template: %d", code)
	}
	code, body := call("ossr_full", "POST", "/api/templates/umami", `{"name":"stats"}`)
	if code != 200 || !strings.Contains(body, `"name":"stats-db"`) || !strings.Contains(body, `"name":"stats"`) {
		t.Fatalf("create: %d %s", code, body)
	}
	app, _ := a.serviceByName("stats")
	vars, _ := a.env(app.ID)
	if vars["DATABASE_URL"] != "${{stats-db.DATABASE_URL}}" || len(vars["APP_SECRET"]) < 32 {
		t.Errorf("app variables: %v", vars)
	}
	db, _ := a.serviceByName("stats-db")
	if dbVars, _ := a.env(db.ID); dbVars["POSTGRES_PASSWORD"] == "" {
		t.Error("the database gets its generated password")
	}
	if code, body := call("ossr_full", "POST", "/api/templates/umami", `{"name":"stats"}`); code != 400 || !strings.Contains(body, "already exists") {
		t.Errorf("same name twice: %d %s", code, body)
	}
	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM services`).Scan(&n)
	if n != 2 {
		t.Errorf("a refused template must create nothing: %d services", n)
	}
	if code, body := call("ossr_full", "POST", "/api/templates/gitea", `{"name":"Bad Name"}`); code != 400 {
		t.Errorf("invalid name: %d %s", code, body)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "create_from_template", `{"template":"uptime-kuma","name":"status"}`); isErr || !strings.Contains(text, `"volume": "/app/data"`) {
		t.Errorf("MCP create_from_template: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_read", "list_templates", `{}`); isErr || !strings.Contains(text, "vaultwarden") {
		t.Errorf("MCP list_templates: %q", text)
	}
}
