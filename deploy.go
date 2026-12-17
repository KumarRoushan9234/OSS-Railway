package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const railpackFrontend = "ghcr.io/railwayapp/railpack-frontend:v0.43.0" // keep in step with the railpack binary in the Dockerfile

var (
	nameRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)
	imageRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]{0,254}$`)
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	branchRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	refRe    = regexp.MustCompile(`\$\{\{\s*([a-z0-9-]+)\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)
)

func (a *App) deployLogPath(id int64) string {
	return filepath.Join(a.cfg.DataDir, "logs", fmt.Sprintf("deploy-%d.log", id))
}

// deploy queues a deployment nobody is watching (a push, a preview, an import). With
// image != "" it skips the build (rollback).
func (a *App) deploy(s *Service, reason, image string) (int64, error) {
	return a.deployAs(requester{}, s, reason, image)
}

// deployAs queues a deployment for by. It may be held until an admin approves it.
func (a *App) deployAs(by requester, s *Service, reason, image string) (int64, error) {
	if s.IsExternal() {
		return 0, errExternal
	}
	a.mu.Lock()
	busy := a.building[s.ID]
	a.mu.Unlock()
	if busy {
		return 0, errDeployRunning
	}
	status, held := "queued", a.holdReason(s, by)
	if held != "" {
		status = "pending"
		reason += " · " + held
		// Only the newest request waits: approving an older one would undo it.
		a.db.Exec(`UPDATE deployments SET status = 'cancelled', finished = ? WHERE service_id = ? AND status = 'pending'`, now(), s.ID)
	}
	res, err := a.db.Exec(`INSERT INTO deployments(service_id, status, message, image, created) VALUES(?, ?, ?, ?, ?)`, s.ID, status, reason, image, now())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if held != "" {
		a.notify("approval", s.ID, fmt.Sprintf("A deploy of %s is waiting for approval (%s)", s.Name, held))
		return id, nil
	}
	return id, a.startDeployment(id, s.ID, image)
}

var errDeployRunning = errors.New("a deploy is already running for this service")

func (a *App) slot() chan struct{} {
	a.slotOnce.Do(func() { a.buildSlot = make(chan struct{}, 1) })
	return a.buildSlot
}

// startDeployment runs a queued deployment when the builder is free. It can be cancelled.
func (a *App) startDeployment(id, serviceID int64, image string) error {
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	if a.building[serviceID] {
		a.mu.Unlock()
		cancel()
		a.setDeployStatus(id, "failed", errDeployRunning.Error())
		return errDeployRunning
	}
	if a.cancels == nil {
		a.cancels = map[int64]context.CancelFunc{}
	}
	a.building[serviceID], a.cancels[id] = true, cancel
	a.mu.Unlock()
	slot := a.slot()
	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.cancels, id)
			a.mu.Unlock()
			cancel()
			a.doneBuilding(serviceID)
		}()
		select {
		case slot <- struct{}{}:
		case <-ctx.Done():
			a.setDeployStatus(id, "cancelled", "")
			return
		}
		defer func() { <-slot }()
		a.runDeploy(ctx, id, serviceID, image)
	}()
	return nil
}

// cancelDeployment stops a waiting or running deployment. The version now serving stays.
func (a *App) cancelDeployment(id int64) error {
	res, err := a.db.Exec(`UPDATE deployments SET status = 'cancelled', finished = ? WHERE id = ? AND status = 'pending'`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	a.mu.Lock()
	cancel := a.cancels[id]
	a.mu.Unlock()
	if cancel == nil {
		return errors.New("that deployment is already finished")
	}
	cancel()
	return nil
}

func (a *App) doneBuilding(id int64) {
	a.mu.Lock()
	delete(a.building, id)
	a.mu.Unlock()
}

func (a *App) setDeployStatus(id int64, status, msg string) {
	if status == "live" || status == "failed" || status == "cancelled" {
		a.db.Exec(`UPDATE deployments SET status = ?, message = CASE WHEN ? = '' THEN message ELSE ? END, finished = ? WHERE id = ?`, status, msg, msg, now(), id)
		return
	}
	a.db.Exec(`UPDATE deployments SET status = ? WHERE id = ?`, status, id)
}

func (a *App) runDeploy(parent context.Context, id, serviceID int64, image string) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	logf, err := os.OpenFile(a.deployLogPath(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		a.setDeployStatus(id, "failed", "cannot open log file")
		return
	}
	defer logf.Close()
	step := func(format string, args ...any) { fmt.Fprintf(logf, "==> "+format+"\n", args...) }

	fail := func(err error) {
		if parent.Err() != nil {
			step("Cancelled")
			a.setDeployStatus(id, "cancelled", "")
			return
		}
		step("Failed: %v", err)
		a.setDeployStatus(id, "failed", firstLine(err.Error()))
		if s, e := a.service(serviceID); e == nil {
			a.notify("deploy_failed", serviceID, fmt.Sprintf("Deploy of %s failed: %s", s.Name, firstLine(err.Error())))
		}
	}

	s, err := a.service(serviceID)
	if err != nil {
		fail(err)
		return
	}
	if s.IsDatabase() {
		a.setDeployStatus(id, "deploying", "")
		if err := a.startDatabase(ctx, s, logf); err != nil {
			fail(err)
			return
		}
		a.setDeployStatus(id, "live", "")
		return
	}

	vars, err := a.resolvedEnv(s)
	if err != nil {
		fail(err)
		return
	}

	if image == "" {
		a.setDeployStatus(id, "building", "")
		image, err = a.build(ctx, s, id, vars, logf, step)
		if err != nil {
			fail(err)
			return
		}
	} else {
		step("Reusing image %s", image)
	}
	a.db.Exec(`UPDATE deployments SET image = ? WHERE id = ?`, image, id)

	a.setDeployStatus(id, "deploying", "")
	port := s.Port
	if port == 0 {
		port = exposedPort(ctx, image)
	}
	if _, ok := vars["PORT"]; !ok {
		vars["PORT"] = strconv.Itoa(port)
	}
	name := fmt.Sprintf("ossr-%s-%d", s.Name, id)
	if err := a.ensureNetworks(ctx, s.ProjectID); err != nil {
		fail(err)
		return
	}
	if s.Predeploy != "" {
		step("Running the pre-deploy command: %s", s.Predeploy)
		if err := a.preDeploy(ctx, s, id, image, vars, logf); err != nil {
			fail(err)
			return
		}
	}
	step("Starting %s (port %d)", name, port)
	// discard removes the new container when it can't take over; the old one keeps serving.
	discard := func(err error) {
		logs, _ := dockerCombined(context.WithoutCancel(ctx), "logs", "--tail", "40", name) // apps write errors to stderr: read both streams
		fmt.Fprintln(logf, logs)
		a.removeContainer(context.WithoutCancel(ctx), name)
		fail(err)
	}
	if err := a.runContainer(ctx, s, id, name, image, vars, logf); err != nil {
		if parent.Err() != nil {
			a.removeContainer(context.WithoutCancel(ctx), name)
		}
		fail(err)
		return
	}
	if s.CheckPath == "" {
		step("Waiting for the app to accept connections on port %d", port)
		err = waitHealthy(ctx, name, port, healthTimeout)
	} else {
		step("Waiting for %s to answer on port %d", s.CheckPath, port)
		err = waitServing(ctx, name, port, s.CheckPath, a.serviceHosts(s)[0], healthTimeout)
	}
	if err != nil {
		discard(err)
		return
	}
	if err := a.publish(ctx, s, name); err != nil {
		discard(err)
		return
	}

	// Past this point the new version is serving; a cancel no longer applies.
	ctx = context.WithoutCancel(ctx)
	old := s.Container
	a.db.Exec(`UPDATE services SET container = ?, port = ? WHERE id = ?`, name, port, s.ID)
	if err := a.reloadProxy(ctx); err != nil {
		step("Warning: proxy reload failed: %v", err)
	}
	if old != "" && old != name {
		step("Stopping previous container %s", old)
		a.removeContainer(ctx, old)
	}
	a.db.Exec(`UPDATE deployments SET status = 'replaced' WHERE service_id = ? AND status = 'live'`, s.ID)
	a.setDeployStatus(id, "live", "")
	for _, h := range a.serviceHosts(s) {
		step("Live at %s", siteURL(h))
	}
	a.pruneImages(ctx, s)
}

const healthTimeout = 90 * time.Second

// build clones the source and produces an image: Dockerfile if present, Railpack otherwise.
func (a *App) build(ctx context.Context, s *Service, id int64, vars map[string]string, logw io.Writer, step func(string, ...any)) (string, error) {
	tag := fmt.Sprintf("ossr/%s:%d", s.Name, id)
	if s.Source == "image" {
		step("Pulling %s", s.Image)
		if err := a.pull(ctx, s.Image, logw); err != nil {
			return "", fmt.Errorf("pull failed: %w", err)
		}
		return s.Image, nil
	}

	dir := filepath.Join(a.cfg.DataDir, "builds", strconv.FormatInt(id, 10))
	os.RemoveAll(dir)
	defer os.RemoveAll(dir)

	if s.Source == "upload" {
		step("Unpacking the uploaded folder")
		if err := a.unpackUpload(s.ID, dir); err != nil {
			return "", err
		}
		return a.buildDir(ctx, s, dir, tag, vars, logw, step)
	}

	url, gitEnv, err := a.cloneSource(ctx, s)
	if err != nil {
		return "", err
	}
	step("Cloning %s (%s)", s.Repo, s.Branch)
	args := []string{"clone", "--depth", "1"}
	if s.Branch != "" {
		args = append(args, "--branch", s.Branch)
	}
	args = append(args, "--", url, dir)
	git := exec.CommandContext(ctx, "git", args...)
	git.Env = append(os.Environ(), gitEnv...)
	git.Env = append(git.Env, "GIT_TERMINAL_PROMPT=0")
	git.WaitDelay = killWait
	git.Stdout, git.Stderr = logw, logw
	if err := git.Run(); err != nil {
		return "", fmt.Errorf("git clone failed: %w", err)
	}
	if sha, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD").Output(); err == nil {
		a.db.Exec(`UPDATE deployments SET commit_sha = ? WHERE id = ?`, strings.TrimSpace(string(sha)), id)
	}

	return a.buildDir(ctx, s, dir, tag, vars, logw, step)
}

// buildDir builds the source in dir: its Dockerfile if it has one, Railpack otherwise.
func (a *App) buildDir(ctx context.Context, s *Service, dir, tag string, vars map[string]string, logw io.Writer, step func(string, ...any)) (string, error) {
	registry, done, err := a.registryArgs()
	if err != nil {
		return "", err
	}
	defer done()
	ctxDir, err := safeJoin(dir, s.RootDir)
	if err != nil {
		return "", err
	}

	if _, err := os.Stat(filepath.Join(ctxDir, "Dockerfile")); err == nil {
		step("Building with Dockerfile")
		if s.BuildCmd != "" {
			step("The build command is ignored: the Dockerfile decides how to build")
		}
		if err := dockerTo(ctx, logw, nil, append(registry, "buildx", "build", "--load", "-t", tag, ctxDir)...); err != nil {
			return "", fmt.Errorf("docker build failed: %w", err)
		}
		return tag, nil
	}

	step("No Dockerfile found, building with Railpack")
	if s.BuildCmd != "" || s.StartCmd != "" {
		all := maps.Clone(vars)
		if s.BuildCmd != "" {
			all["RAILPACK_BUILD_CMD"] = s.BuildCmd
		}
		if s.StartCmd != "" {
			all["RAILPACK_START_CMD"] = s.StartCmd
		}
		vars = all
	}
	keys := sortedKeys(vars)
	plan := filepath.Join(dir, ".ossr-plan.json")
	info := filepath.Join(dir, ".ossr-info.json")
	prepArgs := []string{"prepare", ctxDir, "--plan-out", plan, "--info-out", info}
	for _, k := range keys {
		prepArgs = append(prepArgs, "--env", k+"="+vars[k])
	}
	prep := exec.CommandContext(ctx, "railpack", prepArgs...)
	prep.Stdout, prep.Stderr = logw, logw
	prep.WaitDelay = killWait
	if err := prep.Run(); err != nil {
		return "", fmt.Errorf("railpack could not detect how to build this app (add a Dockerfile): %w", err)
	}

	// Variables reach the build as secret files, outside the build context: never in the docker
	// CLI's environment (see engine.go), never in its arguments.
	secretDir := dir + "-secrets"
	defer os.RemoveAll(secretDir)
	secretArgs, err := writeBuildSecrets(secretDir, vars)
	if err != nil {
		return "", err
	}
	buildArgs := []string{"buildx", "build", "--load", "-t", tag,
		"--build-arg", "BUILDKIT_SYNTAX=" + railpackFrontend,
		"--build-arg", "secrets-hash=" + secretsHash(vars),
		"-f", plan}
	buildArgs = append(append(buildArgs, secretArgs...), ctxDir)
	if err := dockerTo(ctx, logw, nil, append(registry, buildArgs...)...); err != nil {
		return "", fmt.Errorf("build failed: %w", err)
	}
	return tag, nil
}

// writeBuildSecrets writes each variable to its own file in dir (0600) and returns the matching
// `--secret id=KEY,src=FILE` flags. Files are numbered, not named after keys, so names can't clash.
func writeBuildSecrets(dir string, vars map[string]string) ([]string, error) {
	if strings.ContainsAny(dir, `,"`) {
		return nil, errors.New("the data folder's path must not contain commas or quotes")
	}
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var args []string
	for i, k := range sortedKeys(vars) {
		file := filepath.Join(dir, strconv.Itoa(i))
		if err := os.WriteFile(file, []byte(vars[k]), 0o600); err != nil {
			return nil, err
		}
		args = append(args, "--secret", "id="+k+",src="+file)
	}
	return args, nil
}

// appContainer is how an app's deployment runs: on the shared network under its service name,
// restarted unless stopped, with log rotation, its limits and its persistent folder.
func (a *App) appContainer(s *Service, id int64, name, image string, vars map[string]string) containerSpec {
	c := containerSpec{
		Name: name, Image: image, Env: vars, Network: a.network(s.ProjectID), Alias: networkAlias(s), Restart: true,
		Labels:  map[string]string{"ossr.service": strconv.FormatInt(s.ID, 10), "ossr.deployment": strconv.FormatInt(id, 10)},
		LogOpts: logRotation, CPU: s.CPU, MemoryMB: s.Memory,
	}
	if s.StartCmd != "" {
		c.Entrypoint, c.Cmd = []string{"sh", "-c"}, []string{s.StartCmd}
	}
	if s.Volume != "" { // the same named volume follows every deploy, so files survive redeploys
		c.Binds = []string{appVolume(s) + ":" + s.Volume}
	}
	return c
}

// runContainer starts a deployment's container through the Engine API, so variables never reach
// the docker CLI.
func (a *App) runContainer(ctx context.Context, s *Service, id int64, name, image string, vars map[string]string, logw io.Writer) error {
	if err := a.runDetached(ctx, a.appContainer(s, id, name, image, vars), logw); err != nil {
		return fmt.Errorf("container did not start: %w", err)
	}
	return nil
}

// networkAlias lets other apps reach this one by its service name (http://web:3000), as in
// Compose. Names starting with ossr are left out so no app can stand in for the panel or Caddy.
func networkAlias(s *Service) string {
	if strings.HasPrefix(s.Name, "ossr") {
		return ""
	}
	return s.Name
}

// waitHealthy waits until the container is running and accepts TCP on its port.
func waitHealthy(ctx context.Context, name string, port int, timeout time.Duration) error {
	addr := net.JoinHostPort(name, strconv.Itoa(port))
	return waitReady(ctx, name, timeout, fmt.Sprintf("app did not listen on port %d within %s (set the right port in Settings)", port, timeout), func() error {
		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err == nil {
			c.Close()
		}
		return err
	})
}

// waitServing waits until the app answers its health check path with a success or a redirect.
func waitServing(ctx context.Context, name string, port int, path, host string, timeout time.Duration) error {
	target := "http://" + net.JoinHostPort(name, strconv.Itoa(port)) + path
	return waitReady(ctx, name, timeout, fmt.Sprintf("health check %s did not succeed within %s", path, timeout), func() error {
		return probeHTTP(ctx, target, host)
	})
}

// probeHTTP asks as the app's public address, so apps that check the Host header accept it.
func probeHTTP(ctx context.Context, target, host string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Host = host
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("User-Agent", "OSS Railway health check")
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("no answer")
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return errors.New("it answered " + resp.Status)
	}
	return nil
}

// waitReady polls a starting container until probe succeeds, giving up if the container crashes.
func waitReady(ctx context.Context, name string, timeout time.Duration, late string, probe func() error) error {
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		// The restart policy hides crashes ("restarting", or "running" again), so any restart counts as a crash.
		state, _ := docker(ctx, "inspect", "-f", "{{.State.Status}} {{.RestartCount}} {{.State.ExitCode}}", name)
		var status string
		var restarts, exit int
		fmt.Sscan(state, &status, &restarts, &exit)
		if restarts > 0 || status == "exited" || status == "dead" || status == "restarting" {
			return fmt.Errorf("app exited on start (exit code %d); check the start command and logs", exit)
		}
		if status == "running" {
			if last = probe(); last == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if last != nil && strings.HasPrefix(last.Error(), "it answered") {
		return fmt.Errorf("%s: %v", late, last)
	}
	return errors.New(late)
}

func exposedPort(ctx context.Context, image string) int {
	out, err := docker(ctx, "image", "inspect", "-f", "{{json .Config.ExposedPorts}}", image)
	if err == nil {
		var ports map[string]any
		if json.Unmarshal([]byte(out), &ports) == nil {
			var nums []int
			for p := range ports {
				if n, err := strconv.Atoi(strings.Split(p, "/")[0]); err == nil {
					nums = append(nums, n)
				}
			}
			sort.Ints(nums)
			if len(nums) > 0 {
				return nums[0]
			}
		}
	}
	return 3000
}

// resolvedEnv returns a service's env with ${{other.KEY}} references filled in.
func (a *App) resolvedEnv(s *Service) (map[string]string, error) {
	vars, err := a.env(s.ID)
	if err != nil {
		return nil, err
	}
	lookup := func(service, key string) (string, bool) {
		other, err := a.serviceByName(service)
		if err != nil || other.ProjectID != s.ProjectID {
			return "", false // another project's services are on another network
		}
		ov, err := a.env(other.ID)
		if err != nil {
			return "", false
		}
		v, ok := ov[key]
		return v, ok
	}
	return resolveRefs(vars, lookup)
}

func resolveRefs(vars map[string]string, lookup func(service, key string) (string, bool)) (map[string]string, error) {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		var missing string
		out[k] = refRe.ReplaceAllStringFunc(v, func(m string) string {
			p := refRe.FindStringSubmatch(m)
			val, ok := lookup(p[1], p[2])
			if !ok {
				missing = p[1] + "." + p[2]
			}
			return val
		})
		if missing != "" {
			return nil, fmt.Errorf("%s references ${{%s}}, which does not exist", k, missing)
		}
	}
	return out, nil
}

func secretsHash(vars map[string]string) string {
	h := sha256.New()
	for _, k := range sortedKeys(vars) {
		fmt.Fprintf(h, "%s=%s\n", k, vars[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// safeJoin joins a user-supplied subdirectory without allowing escape from base.
func safeJoin(base, sub string) (string, error) {
	if sub == "" || sub == "." || sub == "/" {
		return base, nil
	}
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(sub, "/")))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("root directory must be inside the repository")
	}
	return filepath.Join(base, clean), nil
}

// pruneImages keeps the 3 newest built images per service for rollback.
func (a *App) pruneImages(ctx context.Context, s *Service) { a.removeBuiltImages(ctx, s.ID, 3) }

// removeBuiltImages deletes the images the panel built for a service, keeping the newest `keep`
// for rollbacks.
func (a *App) removeBuiltImages(ctx context.Context, serviceID int64, keep int) {
	for _, img := range a.builtImages(serviceID, keep) {
		docker(ctx, "rmi", img)
	}
}

// builtImages lists a service's built images, newest first, after skipping the newest `keep`.
func (a *App) builtImages(serviceID int64, keep int) []string {
	rows, err := a.db.Query(`SELECT image FROM deployments WHERE service_id = ? AND image LIKE 'ossr/%' ORDER BY id DESC LIMIT -1 OFFSET ?`, serviceID, keep)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var img string
		if rows.Scan(&img) == nil {
			out = append(out, img)
		}
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func (a *App) markStopping(name string) {
	a.mu.Lock()
	a.stopping[name] = time.Now()
	a.mu.Unlock()
}
