package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Backups of the four databases and of apps' persistent folders, restore, and off-site copies.
// A backup is one file in <data>/backups. A restore first backs up the current data, so it can be undone.

const (
	helperImage = "alpine:3.20" // reads and writes volumes for app backups and the Redis restore
	keepBackups = 7
)

// appVolume is an app's persistent folder, mounted at Service.Volume. Databases use dbVolume.
func appVolume(s *Service) string { return "ossr-" + s.Name + "-files" }

// canBackup reports whether a service has data worth backing up.
func canBackup(s *Service) bool {
	switch s.Source {
	case "postgres", "mysql", "redis", "mongo":
		return true
	case "external":
		return false
	}
	return s.Volume != ""
}

type backupPlan struct {
	ext  string
	args []string // a docker command whose standard output is the backup
}

func backupPlanFor(s *Service) (backupPlan, error) {
	c := dbContainer(s)
	switch s.Source {
	case "postgres":
		return backupPlan{".dump", []string{"exec", c, "pg_dump", "-U", "postgres", "-Fc", "app"}}, nil
	case "mysql":
		// Your databases only: restoring MySQL's own system schema would break the server.
		return backupPlan{".sql", []string{"exec", c, "sh", "-c", `export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"; ` +
			`dbs=$(mysql -uroot -N -e "SELECT schema_name FROM information_schema.schemata WHERE schema_name NOT IN ('mysql','sys','information_schema','performance_schema')") && ` +
			`exec mysqldump -uroot --single-transaction --routines --events --add-drop-database --databases $dbs`}}, nil
	case "redis":
		// redis-cli --rdb asks the server for a fresh snapshot; written to a file first so its
		// progress messages can never end up inside the backup.
		return backupPlan{".rdb", []string{"exec", c, "sh", "-c",
			`f=/tmp/ossr-backup.rdb; redis-cli -a "$REDIS_PASSWORD" --no-auth-warning --rdb "$f" >/dev/null && cat "$f"; s=$?; rm -f "$f"; exit $s`}}, nil
	case "mongo":
		return backupPlan{".archive.gz", []string{"exec", c, "sh", "-c",
			`exec mongodump --quiet --archive --gzip -u mongo -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin`}}, nil
	}
	if canBackup(s) {
		return backupPlan{".tar.gz", []string{"run", "--rm", "-v", appVolume(s) + ":/v:ro", helperImage, "tar", "czf", "-", "-C", "/v", "."}}, nil
	}
	return backupPlan{}, errors.New("this service has no data to back up: give it a volume in Settings, or use a database")
}

// backup saves one backup of a service. note says why: daily, manual or before restore.
func (a *App) backup(ctx context.Context, s *Service, note string) (int64, error) {
	plan, err := backupPlanFor(s)
	if err != nil {
		return 0, err
	}
	file, f, err := a.newBackupFile(s.Name, plan.ext)
	if err != nil {
		return 0, err
	}
	path := f.Name()
	cmd := exec.CommandContext(ctx, "docker", plan.args...)
	cmd.Stdout = f
	errOut := &limitedBuffer{max: 4096}
	cmd.Stderr = errOut
	runErr := cmd.Run()
	f.Close()
	status, size := "ok", int64(0)
	if st, err := os.Stat(path); err == nil {
		size = st.Size()
	}
	if runErr != nil || size == 0 {
		status = "failed"
		os.Remove(path)
	}
	res, err := a.db.Exec(`INSERT INTO backups(service_id, file, size, status, created, note) VALUES(?, ?, ?, ?, ?, ?)`, s.ID, file, size, status, now(), note)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if status == "failed" {
		reason := errorLine(errOut.String())
		if reason == "" && runErr != nil {
			reason = runErr.Error()
		}
		msg := fmt.Sprintf("Backup of %s failed: %s", s.Name, reason)
		a.notify("backup_failed", s.ID, msg)
		return id, errors.New(msg)
	}
	if note != "before restore" { // a restore prunes when it is done, never the file it restores
		a.pruneBackups(s.ID, keepBackups)
	}
	if a.offsiteConfigured() {
		go a.uploadOffsite(id, s.Name, path)
	}
	return id, nil
}

// newBackupFile creates a fresh file; a second backup in the same second gets -2, -3, …
func (a *App) newBackupFile(service, ext string) (string, *os.File, error) {
	stamp := time.Now().UTC().Format("20060102-150405")
	for n := 1; n < 100; n++ {
		file := service + "-" + stamp + ext
		if n > 1 {
			file = fmt.Sprintf("%s-%s-%d%s", service, stamp, n, ext)
		}
		f, err := os.OpenFile(filepath.Join(a.cfg.DataDir, "backups", file), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err == nil {
			return file, f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", nil, err
		}
	}
	return "", nil, errors.New("too many backups in one second")
}

func (a *App) pruneBackups(serviceID int64, keep int) {
	rows, err := a.db.Query(`SELECT id, file FROM backups WHERE service_id = ? ORDER BY id DESC LIMIT -1 OFFSET ?`, serviceID, keep)
	if err != nil {
		return
	}
	type old struct {
		id   int64
		file string
	}
	var olds []old
	for rows.Next() {
		var o old
		if rows.Scan(&o.id, &o.file) == nil {
			olds = append(olds, o)
		}
	}
	rows.Close()
	for _, o := range olds {
		os.Remove(filepath.Join(a.cfg.DataDir, "backups", filepath.Base(o.file)))
		a.db.Exec(`DELETE FROM backups WHERE id = ?`, o.id)
	}
}

var restoring sync.Map // service id -> struct{} while its restore runs

// restore replaces a service's data with one of its backups, after backing up what is there now.
func (a *App) restore(ctx context.Context, s *Service, backupID int64) error {
	var file, status string
	if err := a.db.QueryRow(`SELECT file, status FROM backups WHERE id = ? AND service_id = ?`, backupID, s.ID).Scan(&file, &status); err != nil {
		return errors.New("that backup does not belong to this service")
	}
	if status != "ok" {
		return errors.New("that backup failed; choose another one")
	}
	plan, err := backupPlanFor(s)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(file, plan.ext) {
		return fmt.Errorf("that file is not a %s backup", sourceName(s))
	}
	path := filepath.Join(a.cfg.DataDir, "backups", filepath.Base(file))
	if _, err := os.Stat(path); err != nil {
		return errors.New("the backup file is missing on the server")
	}
	if s.IsDatabase() && !containerRunning(ctx, dbContainer(s)) {
		return errors.New("start the database first; it has to be running to restore into it")
	}
	if _, busy := restoring.LoadOrStore(s.ID, struct{}{}); busy {
		return errors.New("a restore is already running for this service")
	}
	defer restoring.Delete(s.ID)

	if _, err := a.backup(ctx, s, "before restore"); err != nil {
		return fmt.Errorf("nothing was changed: the current data could not be backed up first (%v)", err)
	}
	defer a.pruneBackups(s.ID, keepBackups+1) // keep the backup taken just now as well

	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	c := dbContainer(s)
	switch s.Source {
	case "postgres":
		// One transaction: if anything fails, the database is left as it was.
		return dockerIn(ctx, in, "exec", "-i", c, "pg_restore", "-U", "postgres", "-d", "app",
			"--clean", "--if-exists", "--no-owner", "--single-transaction", "--exit-on-error")
	case "mysql":
		return dockerIn(ctx, in, "exec", "-i", c, "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot`)
	case "mongo":
		return dockerIn(ctx, in, "exec", "-i", c, "sh", "-c",
			`exec mongorestore --quiet --archive --gzip --drop --nsExclude 'admin.*' --nsExclude 'config.*' --nsExclude 'local.*' -u mongo -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin`)
	case "redis":
		return a.restoreRedis(ctx, s, in)
	}
	return a.restoreVolume(ctx, s, in)
}

// restoreVolume empties an app's persistent folder and unpacks the backup into it, with the app stopped.
func (a *App) restoreVolume(ctx context.Context, s *Service, in io.Reader) error {
	if s.Container != "" && containerRunning(ctx, s.Container) {
		a.markStopping(s.Container)
		if _, err := docker(ctx, "stop", s.Container); err != nil {
			return err
		}
		defer docker(context.WithoutCancel(ctx), "start", s.Container)
	}
	return dockerIn(ctx, in, "run", "--rm", "-i", "-v", appVolume(s)+":/v", helperImage,
		"sh", "-c", "find /v -mindepth 1 -delete && tar xzf - -C /v")
}

// restoreRedis swaps in the snapshot. Redis loads its append-only log rather than a snapshot, so a
// temporary Redis loads the snapshot and writes a fresh log before the real one starts again.
func (a *App) restoreRedis(ctx context.Context, s *Service, in io.Reader) error {
	c, vol, tmp := dbContainer(s), dbVolume(s), dbContainer(s)+"-restore"
	a.markStopping(c)
	if _, err := docker(ctx, "stop", c); err != nil {
		return err
	}
	bg := context.WithoutCancel(ctx)
	defer docker(bg, "start", c)
	if err := dockerIn(ctx, in, "run", "--rm", "-i", "-v", vol+":/data", helperImage, "sh", "-c",
		`rm -rf /data/appendonlydir /data/appendonly.aof /data/dump.rdb && cat > /data/dump.rdb && chown "$(stat -c %u:%g /data)" /data/dump.rdb`); err != nil {
		return err
	}
	removeContainerQuiet(ctx, tmp)
	defer removeContainerQuiet(bg, tmp)
	if _, err := docker(ctx, "run", "-d", "--name", tmp, "-v", vol+":/data", dbTemplates["redis"].image,
		"redis-server", "--appendonly", "no", "--save", ""); err != nil {
		return err
	}
	cli := func(args ...string) string {
		out, _ := docker(ctx, append([]string{"exec", tmp, "redis-cli"}, args...)...)
		return out
	}
	if !poll(ctx, 60*time.Second, func() bool { return strings.TrimSpace(cli("ping")) == "PONG" }) {
		return errors.New("the snapshot did not load")
	}
	cli("config", "set", "appendonly", "yes") // starts writing a new append-only log from the snapshot
	if !poll(ctx, 5*time.Minute, func() bool { return aofWritten(cli("info", "persistence")) }) {
		return errors.New("Redis did not finish writing its data")
	}
	cli("shutdown")
	docker(ctx, "wait", tmp)
	if _, err := docker(ctx, "start", c); err != nil {
		return err
	}
	return waitHealthy(ctx, c, dbTemplates["redis"].port, 120*time.Second)
}

// aofWritten reads INFO persistence: the log is on, and no rewrite is running or queued.
func aofWritten(info string) bool {
	return strings.Contains(info, "aof_enabled:1") && strings.Contains(info, "aof_rewrite_in_progress:0") &&
		strings.Contains(info, "aof_rewrite_scheduled:0") && strings.Contains(info, "aof_last_bgrewrite_status:ok")
}

func poll(ctx context.Context, timeout time.Duration, ok func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
	return false
}

// dockerIn runs docker with in as its standard input and returns the first line of any error.
func dockerIn(ctx context.Context, in io.Reader, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = in
	errOut := &limitedBuffer{max: 4096}
	cmd.Stderr = errOut
	cmd.Stdout = io.Discard
	if err := cmd.Run(); err != nil {
		if msg := errorLine(errOut.String()); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

// errorLine picks the line of a tool's error output that explains the failure: the last line that
// is not a warning, since tools print warnings first and the real error last.
func errorLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" && !strings.Contains(strings.ToLower(l), "warning") {
			return l
		}
	}
	return firstLine(out)
}

func sourceName(s *Service) string {
	switch s.Source {
	case "postgres":
		return "Postgres"
	case "mysql":
		return "MySQL"
	case "redis":
		return "Redis"
	case "mongo":
		return "MongoDB"
	}
	return "volume"
}

// validVolumePath checks where an app's persistent folder is mounted: an absolute path that is not
// the root or a system directory, which would hide the app's own files or break the container.
func validVolumePath(p string) error {
	if p == "" {
		return nil
	}
	clean := path.Clean(p)
	if !strings.HasPrefix(p, "/") || clean != p || len(p) > 200 || strings.ContainsAny(p, ":,\"'\\ \t\n") {
		return errors.New("volume path must be an absolute folder like /data, without spaces")
	}
	for _, sys := range []string{"/", "/bin", "/sbin", "/lib", "/lib64", "/usr", "/etc", "/proc", "/sys", "/dev", "/run", "/boot"} {
		if clean == sys || (sys != "/" && strings.HasPrefix(clean, sys+"/") && sys != "/usr") {
			return errors.New("choose a folder of your own, like /data; " + clean + " is a system folder")
		}
	}
	return nil
}

// GET /api/backups: the latest backups of every service, newest first, for the Off-site backups page.
func (a *App) handleAllBackups(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(`SELECT b.id, b.service_id, COALESCE(s.name, ''), b.size, b.status, b.created, b.note, b.offsite
		FROM backups b LEFT JOIN services s ON s.id = b.service_id ORDER BY b.id DESC LIMIT 200`)
	if err != nil {
		serverError(w, a, err)
		return
	}
	defer rows.Close()
	type row struct {
		ID      int64  `json:"id"`
		Service int64  `json:"service_id"`
		Name    string `json:"service"`
		Size    int64  `json:"size"`
		Status  string `json:"status"`
		Created int64  `json:"created"`
		Note    string `json:"note"`
		Offsite string `json:"offsite"`
	}
	out := []row{}
	for rows.Next() {
		var b row
		if rows.Scan(&b.ID, &b.Service, &b.Name, &b.Size, &b.Status, &b.Created, &b.Note, &b.Offsite) == nil {
			out = append(out, b)
		}
	}
	writeJSON(w, out)
}
