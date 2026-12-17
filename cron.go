package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Cron jobs: a command run on a schedule in a fresh container of an app's live image, with the
// app's variables, volume and limits. Runs never overlap; a failed run raises an alert.

const (
	cronTimeout  = time.Hour
	cronKeepRuns = 20
	cronOutput   = 64 << 10 // bytes of output kept per run
)

type cronJob struct {
	ID         int64  `json:"id"`
	ServiceID  int64  `json:"service_id"`
	Name       string `json:"name"`
	Schedule   string `json:"schedule"`
	Command    string `json:"command"`
	Enabled    bool   `json:"enabled"`
	LastRun    int64  `json:"last_run"`
	LastStatus string `json:"last_status"` // '' | running | ok | failed
	Next       int64  `json:"next"`        // unix time of the next run; 0 when paused
	Created    int64  `json:"created"`
}

type cronRun struct {
	ID       int64  `json:"id"`
	Started  int64  `json:"started"`
	Finished int64  `json:"finished"`
	Status   string `json:"status"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
	Trigger  string `json:"trigger"` // schedule | manual
}

const cronSchema = `
CREATE TABLE IF NOT EXISTS cron_jobs (
  id INTEGER PRIMARY KEY,
  service_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  schedule TEXT NOT NULL,
  command TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  last_run INTEGER NOT NULL DEFAULT 0,
  last_status TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL,
  UNIQUE (service_id, name)
);
CREATE TABLE IF NOT EXISTS cron_runs (
  id INTEGER PRIMARY KEY,
  job_id INTEGER NOT NULL,
  started INTEGER NOT NULL,
  finished INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL,
  exit_code INTEGER NOT NULL DEFAULT 0,
  output TEXT NOT NULL DEFAULT '',
  trigger TEXT NOT NULL DEFAULT 'schedule'
);
CREATE INDEX IF NOT EXISTS cron_runs_job ON cron_runs(job_id, id);
`

// ---- schedule ----

// cronSpec is a parsed 5-field schedule: minute hour day-of-month month day-of-week.
type cronSpec struct {
	min, hour, dom, month, dow [64]bool
	domAny, dowAny             bool
}

var cronAliases = map[string]string{
	"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@midnight": "0 0 * * *",
	"@weekly": "0 0 * * 0", "@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
}

// parseCron reads a standard cron schedule: *, numbers, ranges (1-5), lists (1,15), steps (*/10, 0-30/5),
// and the shortcuts @hourly, @daily, @weekly, @monthly, @yearly. Day of week 0 and 7 are Sunday.
func parseCron(expr string) (cronSpec, error) {
	var c cronSpec
	expr = strings.TrimSpace(expr)
	if a, ok := cronAliases[strings.ToLower(expr)]; ok {
		expr = a
	}
	f := strings.Fields(expr)
	if len(f) != 5 {
		return c, errors.New("schedule needs 5 fields: minute hour day month weekday, like */15 * * * * or 0 3 * * *")
	}
	fields := []struct {
		set      *[64]bool
		min, max int
		name     string
	}{{&c.min, 0, 59, "minute"}, {&c.hour, 0, 23, "hour"}, {&c.dom, 1, 31, "day"}, {&c.month, 1, 12, "month"}, {&c.dow, 0, 7, "weekday"}}
	for i, fd := range fields {
		if err := parseCronField(f[i], fd.min, fd.max, fd.set); err != nil {
			return c, fmt.Errorf("%s: %v", fd.name, err)
		}
	}
	if c.dow[7] {
		c.dow[0] = true
	}
	c.domAny, c.dowAny = f[2] == "*", f[4] == "*"
	return c, nil
}

func parseCronField(s string, lo, hi int, set *[64]bool) error {
	for _, part := range strings.Split(s, ",") {
		rng, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n < 1 || n > hi {
				return fmt.Errorf("bad step %q", stepStr)
			}
			step = n
		}
		from, to := lo, hi
		switch {
		case rng == "*":
		case strings.Contains(rng, "-"):
			a, b, _ := strings.Cut(rng, "-")
			x, err1 := strconv.Atoi(a)
			y, err2 := strconv.Atoi(b)
			if err1 != nil || err2 != nil || x < lo || y > hi || x > y {
				return fmt.Errorf("bad range %q (allowed %d-%d)", rng, lo, hi)
			}
			from, to = x, y
		default:
			x, err := strconv.Atoi(rng)
			if err != nil || x < lo || x > hi {
				return fmt.Errorf("bad value %q (allowed %d-%d)", rng, lo, hi)
			}
			from, to = x, x
			if hasStep {
				to = hi
			}
		}
		for v := from; v <= to; v += step {
			set[v] = true
		}
	}
	return nil
}

func (c cronSpec) matches(t time.Time) bool {
	if !c.min[t.Minute()] || !c.hour[t.Hour()] || !c.month[int(t.Month())] {
		return false
	}
	dom, dow := c.dom[t.Day()], c.dow[int(t.Weekday())]
	switch {
	case c.domAny && c.dowAny:
		return true
	case c.domAny:
		return dow
	case c.dowAny:
		return dom
	}
	return dom || dow // like cron: when both are set, either one matching is enough
}

// next returns the first matching minute after t, or zero if none within a year and a day.
func (c cronSpec) next(t time.Time) time.Time {
	t = t.Truncate(time.Minute).Add(time.Minute)
	for end := t.Add(366 * 24 * time.Hour); t.Before(end); t = t.Add(time.Minute) {
		if c.matches(t) {
			return t
		}
	}
	return time.Time{}
}

// ---- running ----

var cronRunning sync.Map // job id -> struct{}

// runDueCron starts every enabled job whose schedule matches this minute.
func (a *App) runDueCron(t time.Time) {
	jobs, err := a.cronJobs(0)
	if err != nil {
		a.log.Error("cron list", "err", err)
		return
	}
	for _, j := range jobs {
		if spec, err := parseCron(j.Schedule); err == nil && j.Enabled && spec.matches(t) {
			go a.runCron(j.ID, "schedule")
		}
	}
}

// runCron runs one job now and records the run. It returns the run id, or an error if it could not start.
func (a *App) runCron(jobID int64, trigger string) (int64, error) {
	j, err := a.cronJob(jobID)
	if err != nil {
		return 0, err
	}
	if _, busy := cronRunning.LoadOrStore(j.ID, struct{}{}); busy {
		return 0, errors.New("the previous run of this job is still going")
	}
	s, err := a.service(j.ServiceID)
	if err != nil {
		cronRunning.Delete(j.ID)
		return 0, err
	}
	res, err := a.db.Exec(`INSERT INTO cron_runs(job_id, started, status, trigger) VALUES(?, ?, 'running', ?)`, j.ID, now(), trigger)
	if err != nil {
		cronRunning.Delete(j.ID)
		return 0, err
	}
	runID, _ := res.LastInsertId()
	a.db.Exec(`UPDATE cron_jobs SET last_run = ?, last_status = 'running' WHERE id = ?`, now(), j.ID)
	go func() {
		defer cronRunning.Delete(j.ID)
		ctx, cancel := context.WithTimeout(context.Background(), cronTimeout)
		defer cancel()
		out, code, err := a.execCron(ctx, s, j)
		status := "ok"
		if err != nil || code != 0 {
			status = "failed"
			if err != nil && out == "" {
				out = err.Error()
			}
			reason := lastLine(out)
			if code != 0 {
				reason = fmt.Sprintf("exit code %d: %s", code, reason)
			}
			a.notify("cron_failed", s.ID, fmt.Sprintf("Cron job %s of %s failed (%s)", j.Name, s.Name, reason))
		}
		a.db.Exec(`UPDATE cron_runs SET finished = ?, status = ?, exit_code = ?, output = ? WHERE id = ?`, now(), status, code, out, runID)
		a.db.Exec(`UPDATE cron_jobs SET last_status = ? WHERE id = ?`, status, j.ID)
		a.db.Exec(`DELETE FROM cron_runs WHERE job_id = ? AND id NOT IN (SELECT id FROM cron_runs WHERE job_id = ? ORDER BY id DESC LIMIT ?)`, j.ID, j.ID, cronKeepRuns)
	}()
	return runID, nil
}

// execCron runs the command with sh -c in a new container of the app's live image.
func (a *App) execCron(ctx context.Context, s *Service, j *cronJob) (string, int, error) {
	image, err := a.liveImage(ctx, s)
	if err != nil {
		return "", -1, err
	}
	vars, err := a.resolvedEnv(s)
	if err != nil {
		return "", -1, err
	}
	if err := a.ensureNetworks(ctx, s.ProjectID); err != nil {
		return "", -1, err
	}
	out := &limitedBuffer{max: cronOutput}
	code, err := a.runOnce(ctx, a.cronContainer(s, j, image, vars, fmt.Sprintf("ossr-%s-cron-%d-%d", s.Name, j.ID, time.Now().Unix())), out)
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), -1, fmt.Errorf("stopped after %s", cronTimeout)
	}
	if strings.Contains(out.String(), "executable file not found") {
		return out.String(), 127, errNoShell
	}
	return out.String(), code, err
}

var errNoShell = errors.New("this image has no shell (sh), so it cannot run commands")

// runOnce runs a container to completion, writes its output to w and returns its exit code.
// It is created through the Engine API so variables never reach the docker CLI; `docker start -a`
// then needs none of them.
func (a *App) runOnce(ctx context.Context, spec containerSpec, w io.Writer) (int, error) {
	if _, err := a.createContainer(ctx, spec, io.Discard); err != nil {
		return -1, err
	}
	defer removeContainerQuiet(context.WithoutCancel(ctx), spec.Name) // if it never started, AutoRemove can't
	cmd := exec.CommandContext(ctx, "docker", "start", "-a", spec.Name)
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = w, w, killWait
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		return exit.ExitCode(), nil
	}
	return 0, err
}

// preDeploy runs the service's command in the new image before it takes over: migrations, mostly.
func (a *App) preDeploy(ctx context.Context, s *Service, id int64, image string, vars map[string]string, w io.Writer) error {
	spec := a.cronContainer(s, &cronJob{Command: s.Predeploy}, image, vars, fmt.Sprintf("ossr-%s-predeploy-%d", s.Name, id))
	spec.Labels = map[string]string{"ossr.service": strconv.FormatInt(s.ID, 10), "ossr.cron": "predeploy"} // ossr.cron: its exit is not a crash
	code, err := a.runOnce(ctx, spec, w)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("the pre-deploy command failed with exit code %d; the running version was not changed", code)
	}
	return nil
}

// cronContainer runs the job's command with sh -c in the app's image, with its variables, volume
// and limits, and is removed when it exits. Its output is read by attaching, so it keeps no log.
func (a *App) cronContainer(s *Service, j *cronJob, image string, vars map[string]string, name string) containerSpec {
	c := containerSpec{
		Name: name, Image: image, Env: vars, Network: a.network(s.ProjectID), LogDriver: "none", AutoRemove: true,
		Entrypoint: []string{"sh"}, Cmd: []string{"-c", j.Command}, CPU: s.CPU, MemoryMB: s.Memory,
		Labels: map[string]string{"ossr.service": strconv.FormatInt(s.ID, 10), "ossr.cron": strconv.FormatInt(j.ID, 10)},
	}
	if s.Volume != "" {
		c.Binds = []string{appVolume(s) + ":" + s.Volume}
	}
	return c
}

// liveImage is the image of the app's latest live deployment.
func (a *App) liveImage(ctx context.Context, s *Service) (string, error) {
	if s.IsDatabase() || s.IsExternal() {
		return "", errors.New("cron jobs run in apps deployed here, not in databases or adopted containers")
	}
	var image string
	err := a.db.QueryRow(`SELECT image FROM deployments WHERE service_id = ? AND status = 'live' AND image != '' ORDER BY id DESC LIMIT 1`, s.ID).Scan(&image)
	if err != nil || image == "" {
		return "", errors.New("deploy the app first; cron jobs run in its live image")
	}
	return image, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// ---- storage ----

const cronCols = `id, service_id, name, schedule, command, enabled, last_run, last_status, created`

func scanCron(row interface{ Scan(...any) error }) (*cronJob, error) {
	j := &cronJob{}
	if err := row.Scan(&j.ID, &j.ServiceID, &j.Name, &j.Schedule, &j.Command, &j.Enabled, &j.LastRun, &j.LastStatus, &j.Created); err != nil {
		return nil, err
	}
	if spec, err := parseCron(j.Schedule); err == nil && j.Enabled {
		j.Next = spec.next(time.Now()).Unix()
	}
	return j, nil
}

func (a *App) cronJob(id int64) (*cronJob, error) {
	j, err := scanCron(a.db.QueryRow(`SELECT `+cronCols+` FROM cron_jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("no such cron job")
	}
	return j, err
}

// cronJobs lists a service's jobs, or every job when serviceID is 0.
func (a *App) cronJobs(serviceID int64) ([]*cronJob, error) {
	q, args := `SELECT `+cronCols+` FROM cron_jobs ORDER BY name`, []any{}
	if serviceID != 0 {
		q, args = `SELECT `+cronCols+` FROM cron_jobs WHERE service_id = ? ORDER BY name`, []any{serviceID}
	}
	rows, err := a.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*cronJob{}
	for rows.Next() {
		j, err := scanCron(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ---- API ----

type cronInput struct {
	Name     *string `json:"name"`
	Schedule *string `json:"schedule"`
	Command  *string `json:"command"`
	Enabled  *bool   `json:"enabled"`
}

func (in cronInput) validate(j *cronJob) error {
	if in.Name != nil {
		j.Name = strings.ToLower(strings.TrimSpace(*in.Name))
	}
	if in.Schedule != nil {
		j.Schedule = strings.Join(strings.Fields(*in.Schedule), " ")
	}
	if in.Command != nil {
		j.Command = strings.TrimSpace(*in.Command)
	}
	if in.Enabled != nil {
		j.Enabled = *in.Enabled
	}
	if !nameRe.MatchString(j.Name) {
		return errors.New("name: 2-32 lowercase letters, digits or dashes, starting with a letter")
	}
	if _, err := parseCron(j.Schedule); err != nil {
		return err
	}
	if j.Command == "" || len(j.Command) > 4000 {
		return errors.New("command: up to 4000 characters, run with sh -c")
	}
	return nil
}

// GET /api/services/{id}/cron
func (a *App) handleListCron(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	jobs, err := a.cronJobs(s.ID)
	if err != nil {
		serverError(w, a, err)
		return
	}
	writeJSON(w, jobs)
}

// POST /api/services/{id}/cron {name, schedule, command}
func (a *App) handleCreateCron(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	if s.IsDatabase() || s.IsExternal() {
		httpError(w, http.StatusBadRequest, "cron jobs run in apps deployed here, not in databases or adopted containers")
		return
	}
	var in cronInput
	if !readJSON(w, r, &in) {
		return
	}
	j := &cronJob{ServiceID: s.ID, Enabled: true}
	if err := in.validate(j); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := a.db.Exec(`INSERT INTO cron_jobs(service_id, name, schedule, command, enabled, created) VALUES(?, ?, ?, ?, ?, ?)`, s.ID, j.Name, j.Schedule, j.Command, j.Enabled, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			httpError(w, http.StatusConflict, "this app already has a cron job named "+j.Name)
			return
		}
		serverError(w, a, err)
		return
	}
	id, _ := res.LastInsertId()
	j, _ = a.cronJob(id)
	writeJSON(w, j)
}

func (a *App) cronFromPath(w http.ResponseWriter, r *http.Request) (*cronJob, bool) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return nil, false
	}
	j, err := a.cronJob(id)
	if err != nil {
		httpError(w, http.StatusNotFound, err.Error())
		return nil, false
	}
	return j, true
}

// PATCH /api/cron/{id} {schedule?, command?, enabled?, name?}
func (a *App) handleUpdateCron(w http.ResponseWriter, r *http.Request) {
	j, ok := a.cronFromPath(w, r)
	if !ok {
		return
	}
	var in cronInput
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.validate(j); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := a.db.Exec(`UPDATE cron_jobs SET name = ?, schedule = ?, command = ?, enabled = ? WHERE id = ?`, j.Name, j.Schedule, j.Command, j.Enabled, j.ID); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			httpError(w, http.StatusConflict, "this app already has a cron job named "+j.Name)
			return
		}
		serverError(w, a, err)
		return
	}
	j, _ = a.cronJob(j.ID)
	writeJSON(w, j)
}

// DELETE /api/cron/{id}
func (a *App) handleDeleteCron(w http.ResponseWriter, r *http.Request) {
	j, ok := a.cronFromPath(w, r)
	if !ok {
		return
	}
	a.db.Exec(`DELETE FROM cron_jobs WHERE id = ?`, j.ID)
	a.db.Exec(`DELETE FROM cron_runs WHERE job_id = ?`, j.ID)
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/cron/{id}/run
func (a *App) handleRunCron(w http.ResponseWriter, r *http.Request) {
	j, ok := a.cronFromPath(w, r)
	if !ok {
		return
	}
	s, err := a.service(j.ServiceID)
	if err == nil {
		_, err = a.liveImage(r.Context(), s)
	}
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	runID, err := a.runCron(j.ID, "manual")
	if err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, map[string]any{"run": runID, "status": "running"})
}

// GET /api/cron/{id}/runs
func (a *App) handleCronRuns(w http.ResponseWriter, r *http.Request) {
	j, ok := a.cronFromPath(w, r)
	if !ok {
		return
	}
	rows, err := a.db.Query(`SELECT id, started, finished, status, exit_code, output, trigger FROM cron_runs WHERE job_id = ? ORDER BY id DESC`, j.ID)
	if err != nil {
		serverError(w, a, err)
		return
	}
	defer rows.Close()
	out := []cronRun{}
	for rows.Next() {
		var c cronRun
		if rows.Scan(&c.ID, &c.Started, &c.Finished, &c.Status, &c.ExitCode, &c.Output, &c.Trigger) == nil {
			out = append(out, c)
		}
	}
	writeJSON(w, out)
}
