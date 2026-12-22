package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The panel looking after itself: is there a newer release, update in one click (rolling back
// if the new version does not start), and backups of its own data (database and key).

const (
	panelContainer = "ossr-panel"
	panelDataVol   = "ossr-data"
	updaterName    = "ossr-panel-updater"
)

var releasesURL = "https://api.github.com/repos/KumarRoushan9234/OSS-Railway/releases/latest" // a test points this at a fake server

var versionRe = regexp.MustCompile(`^v?([0-9]{1,4})\.([0-9]{1,4})\.([0-9]{1,6})$`)

// newer reports whether version b is newer than a. Unknown versions are never newer.
func newer(a, b string) bool {
	ma, mb := versionRe.FindStringSubmatch(a), versionRe.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return y > x
		}
	}
	return false
}

func panelVersion(ctx context.Context) string {
	v, _ := docker(ctx, "inspect", "-f", `{{index .Config.Labels "org.opencontainers.image.version"}}`, panelContainer)
	return strings.TrimSpace(v)
}

// checkLatestVersion asks GitHub for the newest release and remembers it.
func (a *App) checkLatestVersion(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, releasesURL, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "oss-railway")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("could not reach GitHub to check for updates")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("GitHub answered " + resp.Status + " to the update check")
	}
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil || !versionRe.MatchString(rel.Tag) {
		return errors.New("GitHub's answer has no version")
	}
	a.setSetting("latest_version", strings.TrimPrefix(rel.Tag, "v"))
	a.setSetting("latest_checked", strconv.FormatInt(now(), 10))
	return nil
}

var panelUpdating atomic.Bool

type panelBackupView struct {
	ID      int64  `json:"id"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
	Created int64  `json:"created"`
	Note    string `json:"note"`
	Offsite string `json:"offsite"`
}

// GET /api/panel[?check=1]: version, newest release, and the panel's own backups.
func (a *App) handlePanel(w http.ResponseWriter, r *http.Request) {
	checkErr := ""
	if r.URL.Query().Get("check") == "1" {
		if err := a.checkLatestVersion(r.Context()); err != nil {
			checkErr = err.Error()
		}
	}
	version := panelVersion(r.Context())
	latest := a.setting("latest_version")
	checked, _ := strconv.ParseInt(a.setting("latest_checked"), 10, 64)
	writeJSON(w, map[string]any{
		"version": version, "latest": latest, "checked": checked, "check_error": checkErr,
		"update_available": newer(version, latest), "updating": panelUpdating.Load(),
		"backups": a.panelBackups(),
	})
}

func (a *App) panelBackups() []panelBackupView {
	out := []panelBackupView{}
	rows, err := a.db.Query(`SELECT id, file, size, created, note, offsite FROM backups WHERE service_id = 0 AND status = 'ok' ORDER BY id DESC`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var b panelBackupView
		rows.Scan(&b.ID, &b.File, &b.Size, &b.Created, &b.Note, &b.Offsite)
		out = append(out, b)
	}
	return out
}

// POST /api/panel/backups
func (a *App) handlePanelBackup(w http.ResponseWriter, r *http.Request) {
	if _, err := a.panelBackup("manual"); err != nil {
		serverError(w, a, err)
		return
	}
	writeJSON(w, a.panelBackups())
}

// panelBackup saves the panel's database and its key, which decrypts the variables and
// settings in it, as one .tar.gz. It holds everything needed to rebuild the panel elsewhere.
func (a *App) panelBackup(note string) (int64, error) {
	dir := filepath.Join(a.cfg.DataDir, "backups")
	snap := filepath.Join(dir, ".panel-snapshot.db")
	os.Remove(snap)
	defer os.Remove(snap)
	// VACUUM INTO writes a consistent copy while the panel keeps running.
	if _, err := a.db.Exec(`VACUUM INTO ?`, snap); err != nil {
		return 0, err
	}
	file, f, err := a.newBackupFile("panel", ".tar.gz")
	if err != nil {
		return 0, err
	}
	path := f.Name()
	err = writeTarGz(f, map[string]string{
		"ossr.db":    snap,
		"secret.key": filepath.Join(a.cfg.DataDir, "secret.key"),
	})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		a.notify("backup_failed", 0, "Backup of the panel failed: "+firstLine(err.Error()))
		return 0, err
	}
	st, _ := os.Stat(path)
	res, err := a.db.Exec(`INSERT INTO backups(service_id, file, size, status, created, note) VALUES(0, ?, ?, 'ok', ?, ?)`, file, st.Size(), now(), note)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	a.pruneBackups(0, keepBackups)
	if a.offsiteConfigured() {
		go a.uploadOffsite(id, "panel", path)
	}
	return id, nil
}

// writeTarGz writes the files (name in the archive -> path on disk) as a gzipped tar.
func writeTarGz(w io.Writer, files map[string]string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"ossr.db", "secret.key"} {
		src, ok := files[name]
		if !ok {
			continue
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		st, err := in.Stat()
		if err == nil {
			err = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: st.Size(), ModTime: st.ModTime()})
		}
		if err == nil {
			_, err = io.Copy(tw, in)
		}
		in.Close()
		if err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// updaterScript replaces the panel container with the new image, the same way install.sh starts
// it, and goes back to the old image if the new one is not still running 30 seconds later.
// $1 new image, $2 old image id, $3 network. OSSR_PUBLIC_IP comes from the updater's environment.
const updaterScript = `set -u
start() {
  docker run -d --name ossr-panel --restart unless-stopped --network "$3" \
    -v /var/run/docker.sock:/var/run/docker.sock -v ossr-data:/data \
    -v /proc:/host/proc:ro -v /:/host/root:ro --cap-add SYS_PTRACE --add-host host.docker.internal:host-gateway \
    -e OSSR_PUBLIC_IP "$1" >/dev/null
}
sleep 2
docker rm -f ossr-panel >/dev/null 2>&1
if start "$1" "" "$3"; then
  sleep 30
  if [ "$(docker inspect -f '{{.State.Running}} {{.RestartCount}}' ossr-panel 2>/dev/null)" = "true 0" ]; then exit 0; fi
fi
echo "the new version did not start; going back to the old one" >&2
docker rm -f ossr-panel >/dev/null 2>&1
start "$2" "" "$3"
`

// POST /api/panel/update: back up, pull the new image, and hand over to a short-lived updater
// container, since the panel cannot replace its own container from inside it.
func (a *App) handlePanelUpdate(w http.ResponseWriter, r *http.Request) {
	if !panelUpdating.CompareAndSwap(false, true) {
		httpError(w, http.StatusConflict, "an update is already running")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Minute)
	defer cancel()
	if err := a.startPanelUpdate(ctx); err != nil {
		panelUpdating.Store(false)
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "updating"})
}

func (a *App) startPanelUpdate(ctx context.Context) error {
	vol, err := docker(ctx, "inspect", "-f", `{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}`, panelContainer)
	if err != nil || vol != panelDataVol {
		return errors.New("this panel was not started by the installer, so it cannot update itself; run the install command again")
	}
	image, err := docker(ctx, "inspect", "-f", "{{.Config.Image}}", panelContainer)
	if err != nil || !imageRe.MatchString(image) {
		return errors.New("could not read the panel's image")
	}
	oldID, err := docker(ctx, "inspect", "-f", "{{.Image}}", panelContainer)
	if err != nil {
		return err
	}
	if _, err := a.panelBackup("before update"); err != nil {
		return errors.New("the panel backup before the update failed: " + firstLine(err.Error()))
	}
	if _, err := docker(ctx, "pull", image); err != nil {
		return errors.New("could not download the new version; try again in a minute")
	}
	newID, err := docker(ctx, "image", "inspect", "-f", "{{.Id}}", image)
	if err != nil {
		return err
	}
	if newID == oldID {
		return errors.New("already on the newest image; the release may still be publishing, try again in a few minutes")
	}
	if isOfficialImage(image) {
		if err := a.verifyRelease(ctx, newID); err != nil {
			return err
		}
	}
	docker(ctx, "rm", "-f", updaterName)
	cmd := exec.CommandContext(ctx, "docker", "run", "-d", "--rm", "--name", updaterName,
		"-v", "/var/run/docker.sock:/var/run/docker.sock", "-e", "OSSR_PUBLIC_IP",
		"--entrypoint", "sh", newID, "-c", updaterScript, "updater", image, oldID, a.cfg.Network)
	cmd.Env = append(os.Environ(), "OSSR_PUBLIC_IP="+a.cfg.PublicIP)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New("could not start the updater: " + lastLines(string(out), 2))
	}
	a.log.Info("panel update started", "image", image)
	return nil
}
