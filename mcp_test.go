package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// mcpCall sends one tools/call and returns the text the agent would see and whether it was an error.
func mcpCall(t *testing.T, url, token, tool, args string) (string, bool) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
	req, _ := http.NewRequest("POST", url+"/api/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Result.Content) == 0 {
		t.Fatalf("%s: unexpected reply %s", tool, raw)
	}
	return out.Result.Content[0].Text, out.Result.IsError
}

func TestMaskSecretsShowsOnlyPureReferences(t *testing.T) {
	got := maskSecrets(map[string]string{
		"REF": "${{db.DATABASE_URL}}", "SECRET": "hunter2", "MIXED": "postgres://u:hunter2@${{db.HOST}}/app", "EMPTY": "",
	})
	want := map[string]string{"REF": "${{db.DATABASE_URL}}", "SECRET": "(hidden)", "MIXED": "(hidden)", "EMPTY": "(hidden)"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
}

func TestMCPControlTools(t *testing.T) {
	a := testApp(t)
	a.db.Exec(`INSERT INTO users(id, email, pass_hash, created) VALUES(1, 'a@b.c', 'x', 0)`)
	a.db.Exec(`INSERT INTO api_tokens(name, token_hash, scope, created) VALUES('r', ?, 'read', 0), ('f', ?, 'full', 0)`, sha256Hex("ossr_read"), sha256Hex("ossr_full"))
	srv := httptest.NewServer(a.routes(fstest.MapFS{"index.html": {Data: []byte("ok")}}))
	defer srv.Close()

	// Every tool says whether it only reads, and nothing can delete a service.
	var list struct {
		Result struct {
			Tools []mcpTool `json:"tools"`
		} `json:"result"`
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer ossr_read")
	res, _ := http.DefaultClient.Do(req)
	json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	names := map[string]bool{}
	for _, tl := range list.Result.Tools {
		names[tl.Name] = true
		i := slices.IndexFunc(mcpTools, func(m mcpTool) bool { return m.Name == tl.Name })
		if i < 0 || tl.Annotations["readOnlyHint"] != !mcpTools[i].write {
			t.Errorf("%s: readOnlyHint does not match what it does", tl.Name)
		}
		if strings.Contains(tl.Name, "delete") || strings.Contains(tl.Name, "remove") {
			t.Errorf("%s: agents must not be able to delete", tl.Name)
		}
	}
	for _, want := range []string{"list_services", "deploy", "create_service", "set_env", "stop", "start", "rollback", "set_limits", "adopt", "create_backup", "search_logs", "metrics", "alerts", "list_external", "list_env", "list_backups", "system_info", "restore_backup", "set_volume", "list_cron_jobs", "set_cron_job", "run_cron_job", "list_templates", "create_from_template", "uptime", "panel_version", "set_uptime_check", "set_alerts", "import_compose", "set_previews"} {
		if !names[want] {
			t.Errorf("tool %s is missing", want)
		}
	}

	// A read-only token cannot change anything.
	for tool, args := range map[string]string{
		"create_service":       `{"name":"web","source":"git","repo":"https://github.com/o/r"}`,
		"set_env":              `{"name":"web","vars":{"A":"1"}}`,
		"set_limits":           `{"name":"web","cpu":1}`,
		"adopt":                `{"containers":["x"]}`,
		"stop":                 `{"name":"web"}`,
		"restore_backup":       `{"name":"web","backup":1}`,
		"set_volume":           `{"name":"web","volume":"/data"}`,
		"set_cron_job":         `{"name":"web","job":"x","schedule":"@daily","command":"true"}`,
		"create_from_template": `{"template":"uptime-kuma","name":"kuma"}`,
		"set_uptime_check":     `{"name":"web","path":"/"}`,
		"set_alerts":           `{"name":"web","alerts":"off"}`,
		"import_compose":       `{"yaml":"services: {a: {image: nginx}}","create":true}`,
		"set_previews":         `{"name":"web","previews":true}`,
	} {
		if text, isErr := mcpCall(t, srv.URL, "ossr_read", tool, args); !isErr || !strings.Contains(text, "read-only") {
			t.Errorf("read token %s: %q", tool, text)
		}
	}

	// A full token can create a service, set variables, and sees values hidden except references.
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "create_service", `{"name":"web","source":"git","repo":"https://github.com/o/r"}`); isErr {
		t.Fatalf("create_service: %s", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "create_service", `{"name":"web","source":"git","repo":"https://github.com/o/r"}`); !isErr || !strings.Contains(text, "already exists") {
		t.Errorf("duplicate name: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "create_service", `{"name":"gh","source":"github","repo":"o/r"}`); !isErr || !strings.Contains(text, "GitHub is not connected") {
		t.Errorf("a GitHub service without the GitHub App must be refused: %q", text)
	}
	mcpCall(t, srv.URL, "ossr_full", "create_service", `{"name":"db","source":"git","repo":"https://github.com/o/d"}`)
	mcpCall(t, srv.URL, "ossr_full", "set_env", `{"name":"db","vars":{"DATABASE_URL":"postgres://x"}}`)
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_env", `{"name":"web","vars":{"SECRET":"hunter2","DB":"${{db.DATABASE_URL}}"}}`); isErr {
		t.Fatalf("set_env: %s", text)
	}
	text, _ := mcpCall(t, srv.URL, "ossr_read", "list_env", `{"name":"web"}`)
	if strings.Contains(text, "hunter2") || !strings.Contains(text, `"SECRET": "(hidden)"`) || !strings.Contains(text, "${{db.DATABASE_URL}}") {
		t.Errorf("list_env must hide values but show references: %s", text)
	}
	// The same read-only token on the REST API sees the same masked values; a full token sees them.
	var webID int64
	a.db.QueryRow(`SELECT id FROM services WHERE name = 'web'`).Scan(&webID)
	for token, wantSecret := range map[string]bool{"ossr_read": false, "ossr_full": true} {
		req, _ := http.NewRequest("GET", srv.URL+"/api/services/"+strconv.FormatInt(webID, 10)+"/env", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if strings.Contains(string(body), "hunter2") != wantSecret || !strings.Contains(string(body), "${{db.DATABASE_URL}}") {
			t.Errorf("REST env with %s: %s", token, body)
		}
	}
	a.db.Exec(`INSERT INTO backups(id, service_id, file, status, created) VALUES(1, ?, 'x.dump', 'ok', 0)`, webID)
	req, _ = http.NewRequest("GET", srv.URL+"/api/backups/1/download", nil)
	req.Header.Set("Authorization", "Bearer ossr_read")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("a read-only token must not download a database dump: %d", res.StatusCode)
	}
	if _, isErr := mcpCall(t, srv.URL, "ossr_full", "set_env", `{"name":"web","unset":["SECRET"]}`); isErr {
		t.Error("unset failed")
	}
	if text, _ := mcpCall(t, srv.URL, "ossr_read", "list_env", `{"name":"web"}`); strings.Contains(text, "SECRET") || !strings.Contains(text, "DB") {
		t.Errorf("unset should remove only SECRET: %s", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_limits", `{"name":"web","cpu":0.5,"memory_mb":256}`); isErr || !strings.Contains(text, `"memory": 256`) {
		t.Errorf("set_limits: %s", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_limits", `{"name":"web","cpu":100}`); !isErr || !strings.Contains(text, "CPU limit") {
		t.Errorf("limits validated by the same rules as the dashboard: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_volume", `{"name":"web","volume":"/etc"}`); !isErr || !strings.Contains(text, "system folder") {
		t.Errorf("set_volume must use the same rules as the dashboard: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_volume", `{"name":"web","volume":"/data"}`); isErr || !strings.Contains(text, "/data") {
		t.Errorf("set_volume: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_cron_job", `{"name":"web","job":"nightly","schedule":"0 3 * * *","command":"echo hi"}`); isErr || !strings.Contains(text, `"schedule": "0 3 * * *"`) {
		t.Errorf("create cron job: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_cron_job", `{"name":"web","job":"nightly","enabled":false}`); isErr || !strings.Contains(text, `"enabled": false`) || !strings.Contains(text, "echo hi") {
		t.Errorf("pause keeps the command: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_read", "list_cron_jobs", `{"name":"web"}`); isErr || !strings.Contains(text, "nightly") {
		t.Errorf("list cron jobs: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "run_cron_job", `{"name":"web","job":"nightly"}`); !isErr || !strings.Contains(text, "deploy the app first") {
		t.Errorf("run before any deploy: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_uptime_check", `{"name":"web","path":"/health"}`); isErr || !strings.Contains(text, "web.localhost/health") {
		t.Errorf("set_uptime_check: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_read", "uptime", `{}`); isErr || !strings.Contains(text, `"name": "web"`) {
		t.Errorf("uptime lists checked apps: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_alerts", `{"name":"web","alerts":"failures"}`); isErr || !strings.Contains(text, "failures") {
		t.Errorf("set_alerts: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_alerts", `{"name":"web","alerts":"loud"}`); !isErr || !strings.Contains(text, "all, failures or off") {
		t.Errorf("set_alerts validates: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "import_compose", `{"yaml":"services: {cache: {image: redis}}"}`); isErr || !strings.Contains(text, `"name": "cache"`) {
		t.Errorf("import_compose plan: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "set_previews", `{"name":"web","previews":true}`); !isErr || !strings.Contains(text, "GitHub") {
		t.Errorf("set_previews on a git service: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_read", "panel_version", `{}`); isErr || strings.Contains(text, "backups") || !strings.Contains(text, "update_available") {
		t.Errorf("panel_version: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "restore_backup", `{"name":"web","backup":12345}`); !isErr || !strings.Contains(text, "does not belong") {
		t.Errorf("restore of an unknown backup: %q", text)
	}
	if text, isErr := mcpCall(t, srv.URL, "ossr_full", "rollback", `{"name":"web"}`); !isErr || !strings.Contains(text, "no earlier build") {
		t.Errorf("rollback with nothing to go back to: %q", text)
	}
	if _, isErr := mcpCall(t, srv.URL, "ossr_full", "stop", `{"name":"nope"}`); !isErr {
		t.Error("unknown service should be an error")
	}
	for _, tool := range []string{"alerts", "metrics", "search_logs"} {
		args := `{}`
		if tool == "search_logs" {
			args = `{"query":"error"}`
		}
		if text, isErr := mcpCall(t, srv.URL, "ossr_read", tool, args); isErr {
			t.Errorf("%s: %s", tool, text)
		}
	}

	// Changes made through MCP are in the audit log, with the tool name and target.
	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM audit WHERE action = 'MCP set_env' AND target = 'web'`).Scan(&n)
	if n != 2 {
		t.Errorf("audit rows for set_env: %d, want 2", n)
	}
}
