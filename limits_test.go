package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Apps, databases and cron jobs all start with the same limits, and swap never adds to memory.
func TestResourceLimits(t *testing.T) {
	a := &App{cfg: Config{Network: "ossr"}}
	none := &Service{ID: 1, Name: "web"}
	limited := &Service{ID: 1, Name: "web", Source: "postgres", CPU: 0.5, Memory: 256}
	job := &cronJob{ID: 2, Command: "true"}
	for name, h := range map[string]engineHostConfig{
		"app":      a.appContainer(none, 1, "c", "img", nil).body().HostConfig,
		"database": a.databaseContainer(&Service{Name: "db", Source: "postgres"}, nil).body().HostConfig,
		"cron":     a.cronContainer(none, job, "img", nil, "c").body().HostConfig,
	} {
		if h.NanoCPUs != 0 || h.Memory != 0 || h.MemorySwap != 0 {
			t.Errorf("%s without limits: %+v", name, h)
		}
	}
	for name, h := range map[string]engineHostConfig{
		"app":      a.appContainer(limited, 1, "c", "img", nil).body().HostConfig,
		"database": a.databaseContainer(limited, nil).body().HostConfig,
		"cron":     a.cronContainer(limited, job, "img", nil, "c").body().HostConfig,
	} {
		if h.NanoCPUs != 500_000_000 || h.Memory != 256<<20 || h.MemorySwap != 256<<20 {
			t.Errorf("%s limits: cpu %d, memory %d, swap %d", name, h.NanoCPUs, h.Memory, h.MemorySwap)
		}
	}
}

// A crash alert says whether Docker is bringing the service back.
func TestCrashMessage(t *testing.T) {
	for state, want := range map[string]string{
		"restarting": "web crashed (exit code 1) and is restarting",
		"running":    "web crashed (exit code 1) and is restarting",
		"exited":     "web stopped (exit code 1) and was not restarted",
		"":           "web stopped (exit code 1) and was not restarted",
	} {
		if got := crashMessage("web", "1", state); got != want {
			t.Errorf("%q: got %q", state, got)
		}
	}
}

// Deleting a service deletes its backups: ids are reused, and an old backup must never be
// offered to the next service that gets the same id.
func TestDeleteServiceDropsItsBackups(t *testing.T) {
	a := testApp(t)
	a.cfg.DataDir = t.TempDir()
	os.MkdirAll(filepath.Join(a.cfg.DataDir, "backups"), 0o700)
	res, _ := a.db.Exec(`INSERT INTO services(name, source, created) VALUES('db', 'postgres', 0)`)
	id, _ := res.LastInsertId()
	for _, f := range []string{"db-1.dump", "other-1.dump"} {
		os.WriteFile(filepath.Join(a.cfg.DataDir, "backups", f), []byte("x"), 0o600)
	}
	a.db.Exec(`INSERT INTO backups(service_id, file, size, status, created, note) VALUES(?, 'db-1.dump', 1, 'ok', 0, ''), (999, 'other-1.dump', 1, 'ok', 0, '')`, id)
	s, _ := a.service(id)
	a.deleteService(context.Background(), s)

	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM backups WHERE service_id = ?`, id).Scan(&n)
	if n != 0 {
		t.Errorf("%d backup rows left", n)
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DataDir, "backups", "db-1.dump")); !os.IsNotExist(err) {
		t.Errorf("backup file left: %v", err)
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DataDir, "backups", "other-1.dump")); err != nil {
		t.Errorf("another service's backup was removed: %v", err)
	}
}

// Deleting a service removes every image built for it; a deploy keeps the newest three.
func TestBuiltImages(t *testing.T) {
	a := testApp(t)
	for i := 1; i <= 5; i++ {
		a.db.Exec(`INSERT INTO deployments(service_id, status, image, created) VALUES(7, 'replaced', ?, 0)`, "ossr/web:"+strconv.Itoa(i))
	}
	a.db.Exec(`INSERT INTO deployments(service_id, status, image, created) VALUES(7, 'live', 'nginx:alpine', 0), (8, 'live', 'ossr/other:1', 0)`)
	if got := a.builtImages(7, 3); !slices.Equal(got, []string{"ossr/web:2", "ossr/web:1"}) {
		t.Errorf("prune keeps the newest 3: got %v", got)
	}
	if got := a.builtImages(7, 0); len(got) != 5 || slices.Contains(got, "nginx:alpine") || slices.Contains(got, "ossr/other:1") {
		t.Errorf("delete removes only this service's built images: got %v", got)
	}
}

// A memory limit under what the service uses right now is refused: Docker would accept it and
// then kill the service again and again.
func TestMemoryLimitBelowUse(t *testing.T) {
	ts := newTestServer(t)
	a := ts.a
	res, _ := a.db.Exec(`INSERT INTO services(name, source, created) VALUES('db', 'postgres', 0)`)
	id, _ := res.LastInsertId()
	a.saveSample(time.Now().Unix(), strconv.FormatInt(id, 10), sample{mem: 300 << 20})
	path := "/api/services/" + strconv.FormatInt(id, 10)
	if code, body := ts.call("ossr_full", "PATCH", path, `{"memory":256}`); code != 400 || !strings.Contains(body, "uses 301 MB") {
		t.Errorf("limit below use: %d %s", code, body)
	}
	if code, body := ts.call("ossr_full", "PATCH", path, `{"memory":512}`); code != 200 {
		t.Errorf("limit above use: %d %s", code, body)
	}
	if code, body := ts.call("ossr_full", "PATCH", path, `{"memory":0}`); code != 200 {
		t.Errorf("no limit: %d %s", code, body)
	}
}

// A cron run exiting is the job finishing, not the service crashing.
func TestCronExitIsNotACrash(t *testing.T) {
	a := testApp(t)
	res, _ := a.db.Exec(`INSERT INTO services(name, source, created) VALUES('web', 'image', 0)`)
	id, _ := res.LastInsertId()
	sid := strconv.FormatInt(id, 10)
	a.handleEvent([]byte(`{"Action":"die","Actor":{"Attributes":{"name":"ossr-web-cron-1-1","exitCode":"0","ossr.service":"` + sid + `","ossr.cron":"1"}}}`))
	a.handleEvent([]byte(`{"Action":"oom","Actor":{"Attributes":{"name":"ossr-web-cron-1-2","ossr.service":"` + sid + `","ossr.cron":"1"}}}`))
	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM alerts`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d alerts from cron runs", n)
	}
	a.handleEvent([]byte(`{"Action":"oom","Actor":{"Attributes":{"name":"ossr-web-1","ossr.service":"` + sid + `"}}}`))
	a.db.QueryRow(`SELECT COUNT(*) FROM alerts`).Scan(&n)
	if n != 1 {
		t.Fatalf("the service's own out-of-memory: %d alerts", n)
	}
}
