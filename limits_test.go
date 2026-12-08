package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Apps, databases and cron jobs all start with the same limits, and swap never adds to memory.
func TestLimitArgs(t *testing.T) {
	if got := limitArgs(&Service{}); len(got) != 0 {
		t.Fatalf("no limits: %v", got)
	}
	got := limitArgs(&Service{CPU: 0.5, Memory: 256})
	want := []string{"--cpus", "0.50", "--memory", "256m", "--memory-swap", "256m"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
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
