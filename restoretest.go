package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Restore tests: a backup is restored into a throwaway database with no network, which shows it
// can be used before anyone needs it. The real service is never touched.

var restoreTesting sync.Mutex // one at a time: each starts a database

const restoreReadyTimeout = 3 * time.Minute

// testBackup restores one backup somewhere disposable and records the result on it.
func (a *App) testBackup(ctx context.Context, s *Service, backupID int64) error {
	var file string
	if err := a.db.QueryRow(`SELECT file FROM backups WHERE id = ? AND service_id = ? AND status = 'ok'`, backupID, s.ID).Scan(&file); err != nil {
		return errors.New("that backup does not belong to this service")
	}
	restoreTesting.Lock()
	defer restoreTesting.Unlock()
	err := a.tryRestore(ctx, s, filepath.Join(a.cfg.DataDir, "backups", filepath.Base(file)))
	result := "ok"
	if err != nil {
		result = firstLine(err.Error())
	}
	a.db.Exec(`UPDATE backups SET tested = ?, test_result = ? WHERE id = ?`, now(), result, backupID)
	return err
}

func (a *App) tryRestore(ctx context.Context, s *Service, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return errors.New("the backup file is missing on the server")
	}
	defer f.Close()
	if !s.IsDatabase() { // a folder: every file in the archive must read back
		return dockerIn(ctx, f, "run", "--rm", "-i", "--network", "none", helperImage, "tar", "tzf", "-")
	}
	name := "ossr-restore-test-" + strconv.FormatInt(s.ID, 10)
	t := dbTemplates[s.Source]
	vars := t.vars("localhost", randomPassword())
	spec := containerSpec{Name: name, Image: t.image, Cmd: t.cmd, Env: vars, Network: "none",
		Labels: map[string]string{"ossr.role": "restoretest"}, MemoryMB: 1024}
	if s.Source == "redis" { // load the snapshot itself, not an append-only log
		spec.Cmd = []string{"redis-server", "--appendonly", "no"}
	}
	remove := func() { docker(context.WithoutCancel(ctx), "rm", "-f", "-v", name) }
	remove()
	defer remove()
	if _, err := a.createContainer(ctx, spec, io.Discard); err != nil {
		return err
	}
	if s.Source == "redis" {
		if err := copyInto(ctx, path, name+":/data/dump.rdb"); err != nil {
			return err
		}
	}
	if _, err := docker(ctx, "start", name); err != nil {
		return err
	}
	inside := func(script string) error {
		_, err := docker(ctx, "exec", name, "sh", "-c", script)
		return err
	}
	ready := map[string]string{ // over TCP, so a database still initialising doesn't count
		"postgres": `pg_isready -h 127.0.0.1 -U postgres`,
		"mysql":    `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysqladmin ping -h127.0.0.1 --protocol=tcp -uroot`,
		"mongo":    `test -f /tmp/ready || mongosh --quiet -u mongo -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin --eval 'db.adminCommand({ping:1})'`,
		"redis":    `redis-cli ping | grep -q PONG`,
	}[s.Source]
	if !poll(ctx, restoreReadyTimeout, func() bool {
		if s.Source == "mongo" { // it restarts once after creating the first user
			logs, _ := dockerCombined(ctx, "logs", name)
			if !strings.Contains(logs, "MongoDB init process complete") {
				return false
			}
		}
		return inside(ready) == nil
	}) {
		return errors.New("the test database did not start; a Redis snapshot that can't be loaded does this")
	}
	exec := []string{"exec", "-i", name}
	switch s.Source {
	case "postgres":
		return dockerIn(ctx, f, append(exec, "pg_restore", "-U", "postgres", "-d", "app", "--no-owner", "--single-transaction", "--exit-on-error")...)
	case "mysql":
		return dockerIn(ctx, f, append(exec, "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot`)...)
	case "mongo":
		return dockerIn(ctx, f, append(exec, "sh", "-c", `exec mongorestore --quiet --archive --gzip --drop --nsExclude 'admin.*' --nsExclude 'config.*' --nsExclude 'local.*' -u mongo -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin`)...)
	}
	return inside(`redis-cli dbsize`)
}

// copyInto copies a backup file into a container, readable by the database's own user.
func copyInto(ctx context.Context, from, to string) error {
	dir, err := os.MkdirTemp(filepath.Dir(from), ".restore-test-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "dump.rdb")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	_, err = docker(ctx, "cp", tmp, to)
	return err
}

// restoreTestDue says whether this week's round should start: Sunday from 04:00, after the daily
// backup, and once per week. It returns the week's key to remember.
func restoreTestDue(now time.Time, lastWeek string) (week string, due bool) {
	year, number := now.ISOWeek()
	week = fmt.Sprintf("%d-%d", year, number)
	return week, now.Weekday() == time.Sunday && now.Hour() >= 4 && week != lastWeek
}

// testLatestBackups is the weekly round: the newest backup of everything that has one.
func (a *App) testLatestBackups(ctx context.Context) {
	services, _ := a.services()
	for _, s := range services {
		if !canBackup(s) {
			continue
		}
		var id int64
		if a.db.QueryRow(`SELECT id FROM backups WHERE service_id = ? AND status = 'ok' ORDER BY id DESC LIMIT 1`, s.ID).Scan(&id) != nil {
			continue
		}
		tctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		if err := a.testBackup(tctx, s, id); err != nil {
			a.notify("backup_failed", s.ID, fmt.Sprintf("Restore test of %s failed: %s", s.Name, firstLine(err.Error())))
		}
		cancel()
	}
}

// POST /api/services/{id}/backups/{backup}/test
func (a *App) handleTestBackup(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("backup"), 10, 64)
	if err != nil {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Minute)
	defer cancel()
	if err := a.testBackup(ctx, s, id); err != nil {
		httpError(w, http.StatusBadRequest, "the restore test failed: "+firstLine(err.Error()))
		return
	}
	writeJSON(w, map[string]string{"result": "ok"})
}
