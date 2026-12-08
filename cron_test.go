package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04 Mon", s, time.UTC)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCronSchedules(t *testing.T) {
	cases := []struct {
		expr string
		yes  []string
		no   []string
	}{
		{"*/15 * * * *", []string{"2026-12-07 10:00 Mon", "2026-12-07 10:45 Mon"}, []string{"2026-12-07 10:01 Mon", "2026-12-07 10:50 Mon"}},
		{"0 3 * * *", []string{"2026-12-07 03:00 Mon"}, []string{"2026-12-07 04:00 Mon", "2026-12-07 03:01 Mon"}},
		{"30 9 * * 1-5", []string{"2026-12-07 09:30 Mon", "2026-12-11 09:30 Fri"}, []string{"2026-12-12 09:30 Sat", "2026-12-13 09:30 Sun"}},
		{"0 0 * * 7", []string{"2026-12-13 00:00 Sun"}, []string{"2026-12-12 00:00 Sat"}},
		{"0 12 1,15 * *", []string{"2026-12-01 12:00 Tue", "2026-12-15 12:00 Tue"}, []string{"2026-12-02 12:00 Wed"}},
		{"0 0 1 * 1", []string{"2026-12-01 00:00 Tue", "2026-12-07 00:00 Mon"}, []string{"2026-12-08 00:00 Tue"}}, // day OR weekday, like cron
		{"5-10/5 * * * *", []string{"2026-12-07 10:05 Mon", "2026-12-07 10:10 Mon"}, []string{"2026-12-07 10:06 Mon", "2026-12-07 10:15 Mon"}},
		{"@hourly", []string{"2026-12-07 10:00 Mon"}, []string{"2026-12-07 10:30 Mon"}},
		{"@daily", []string{"2026-12-07 00:00 Mon"}, []string{"2026-12-07 12:00 Mon"}},
	}
	for _, c := range cases {
		spec, err := parseCron(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		for _, y := range c.yes {
			if !spec.matches(at(y)) {
				t.Errorf("%s should run at %s", c.expr, y)
			}
		}
		for _, n := range c.no {
			if spec.matches(at(n)) {
				t.Errorf("%s should not run at %s", c.expr, n)
			}
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8", "*/0 * * * *", "a * * * *", "5-1 * * * *", "* * * * * *"} {
		if _, err := parseCron(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	spec, _ := parseCron("0 3 * * *")
	if got := spec.next(at("2026-12-07 03:00 Mon")); !got.Equal(at("2026-12-08 03:00 Tue")) {
		t.Errorf("next after 03:00 is tomorrow's 03:00, got %s", got)
	}
	feb30, _ := parseCron("0 0 30 2 *")
	if !feb30.next(at("2026-12-07 00:00 Mon")).IsZero() {
		t.Error("a schedule that never matches has no next run")
	}
}

func TestCronAPI(t *testing.T) {
	a := testApp(t)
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
	a.db.Exec(`INSERT INTO services(id, name, source, image, created) VALUES(1, 'web', 'image', 'nginx', 0), (2, 'pg', 'postgres', '', 0)`)
	if code, body := call("ossr_full", "POST", "/api/services/2/cron", `{"name":"x","schedule":"@daily","command":"true"}`); code != 400 || !strings.Contains(body, "databases") {
		t.Errorf("cron on a database: %d %s", code, body)
	}
	if code, body := call("ossr_full", "POST", "/api/services/1/cron", `{"name":"clean","schedule":"61 * * * *","command":"true"}`); code != 400 || !strings.Contains(body, "minute") {
		t.Errorf("bad schedule: %d %s", code, body)
	}
	if code, _ := call("ossr_read", "POST", "/api/services/1/cron", `{"name":"clean","schedule":"@daily","command":"true"}`); code != 403 {
		t.Errorf("read-only token creating a job: %d", code)
	}
	code, body := call("ossr_full", "POST", "/api/services/1/cron", `{"name":"clean","schedule":"0  3 * * *","command":"rm -rf /tmp/cache/*"}`)
	if code != 200 || !strings.Contains(body, `"schedule":"0 3 * * *"`) || !strings.Contains(body, `"next":`) {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, _ := call("ossr_full", "POST", "/api/services/1/cron", `{"name":"clean","schedule":"@daily","command":"true"}`); code != 409 {
		t.Errorf("duplicate name: %d", code)
	}
	var id int64
	a.db.QueryRow(`SELECT id FROM cron_jobs WHERE name = 'clean'`).Scan(&id)
	cid := strconv.FormatInt(id, 10)
	if code, body := call("ossr_full", "PATCH", "/api/cron/"+cid, `{"enabled":false}`); code != 200 || !strings.Contains(body, `"enabled":false`) || !strings.Contains(body, `"next":0`) {
		t.Errorf("pause: %d %s", code, body)
	}
	if code, body := call("ossr_full", "POST", "/api/cron/"+cid+"/run", ``); code != 400 || !strings.Contains(body, "deploy the app first") {
		t.Errorf("run with no live image: %d %s", code, body)
	}
	if code, body := call("ossr_read", "GET", "/api/services/1/cron", ``); code != 200 || !strings.Contains(body, "clean") {
		t.Errorf("list: %d %s", code, body)
	}
	if code, body := call("ossr_read", "GET", "/api/cron/"+cid+"/runs", ``); code != 200 || body != "[]\n" {
		t.Errorf("runs: %d %s", code, body)
	}
	if code, _ := call("ossr_full", "DELETE", "/api/cron/"+cid, ``); code != 204 {
		t.Errorf("delete: %d", code)
	}
}
