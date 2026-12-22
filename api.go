package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func (a *App) routes(dist fs.FS) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/me", a.handleMe)
	m.HandleFunc("POST /api/setup", csrfOnly(a.handleSetup))
	m.HandleFunc("POST /api/login", csrfOnly(a.handleLogin))
	m.HandleFunc("POST /api/logout", a.authSession(a.handleLogout))

	m.HandleFunc("GET /api/overview", a.auth(a.handleOverview))
	m.HandleFunc("GET /api/services", a.auth(a.handleServices))
	m.HandleFunc("POST /api/services", a.auth(a.handleCreateService))
	m.HandleFunc("GET /api/services/{id}", a.auth(a.handleService))
	m.HandleFunc("PATCH /api/services/{id}", a.auth(a.handleUpdateService))
	m.HandleFunc("DELETE /api/services/{id}", a.auth(a.handleDeleteService))
	m.HandleFunc("GET /api/services/{id}/env", a.auth(a.handleGetEnv))
	m.HandleFunc("PUT /api/services/{id}/env", a.auth(a.handlePutEnv))
	m.HandleFunc("POST /api/services/{id}/deploy", a.auth(a.handleDeploy))
	m.HandleFunc("POST /api/services/{id}/upload", a.auth(a.handleUpload))
	m.HandleFunc("POST /api/deployments/{id}/cancel", a.auth(a.handleCancel))
	m.HandleFunc("POST /api/deployments/{id}/approve", a.admin(a.handleApprove))
	m.HandleFunc("POST /api/services/{id}/backups/{backup}/test", a.auth(a.handleTestBackup))
	m.HandleFunc("GET /api/projects", a.auth(a.handleProjects))
	m.HandleFunc("POST /api/projects", a.auth(a.handleCreateProject))
	m.HandleFunc("DELETE /api/projects/{id}", a.auth(a.handleDeleteProject))
	m.HandleFunc("POST /api/projects/{id}/copy", a.auth(a.handleCopyProject))
	m.HandleFunc("GET /api/registries", a.admin(a.handleRegistries))
	m.HandleFunc("POST /api/registries", a.admin(a.handleSaveRegistry))
	m.HandleFunc("DELETE /api/registries/{host}", a.admin(a.handleDeleteRegistry))
	m.HandleFunc("POST /api/services/{id}/terminal", a.adminSession(a.handleOpenTerminal))
	m.HandleFunc("GET /api/terminal/{session}", a.adminSession(a.handleTerminalOutput))
	m.HandleFunc("POST /api/terminal/{session}", a.adminSession(a.handleTerminalInput))
	m.HandleFunc("DELETE /api/terminal/{session}", a.adminSession(a.handleCloseTerminal))
	m.HandleFunc("POST /api/services/{id}/restart", a.auth(a.handleRestart))
	m.HandleFunc("GET /api/services/{id}/deployments", a.auth(a.handleDeployments))
	m.HandleFunc("GET /api/services/{id}/logs", a.auth(a.handleRuntimeLogs))
	m.HandleFunc("GET /api/services/{id}/metrics", a.auth(a.handleServiceMetrics))
	m.HandleFunc("GET /api/services/{id}/backups", a.auth(a.handleBackups))
	m.HandleFunc("POST /api/services/{id}/backups", a.auth(a.handleCreateBackup))
	m.HandleFunc("GET /api/backups/{id}/download", a.auth(a.handleDownloadBackup))
	m.HandleFunc("POST /api/services/{id}/backups/{backup}/restore", a.auth(a.handleRestoreBackup))
	m.HandleFunc("GET /api/templates", a.auth(a.handleTemplates))
	m.HandleFunc("POST /api/compose", a.auth(a.handleCompose))
	m.HandleFunc("POST /api/templates/{id}", a.auth(a.handleCreateFromTemplate))
	m.HandleFunc("GET /api/services/{id}/cron", a.auth(a.handleListCron))
	m.HandleFunc("POST /api/services/{id}/cron", a.auth(a.handleCreateCron))
	m.HandleFunc("PATCH /api/cron/{id}", a.auth(a.handleUpdateCron))
	m.HandleFunc("DELETE /api/cron/{id}", a.auth(a.handleDeleteCron))
	m.HandleFunc("POST /api/cron/{id}/run", a.auth(a.handleRunCron))
	m.HandleFunc("GET /api/cron/{id}/runs", a.auth(a.handleCronRuns))
	m.HandleFunc("POST /api/settings/test-s3", a.admin(a.handleTestS3))
	m.HandleFunc("GET /api/services/{id}/uptime", a.auth(a.handleUptime))
	m.HandleFunc("GET /api/panel", a.auth(a.handlePanel))
	m.HandleFunc("POST /api/panel/update", a.admin(a.handlePanelUpdate))
	m.HandleFunc("POST /api/panel/backups", a.admin(a.handlePanelBackup))
	m.HandleFunc("GET /api/team", a.adminSession(a.handleTeam))
	m.HandleFunc("POST /api/team/invites", a.adminSession(a.handleCreateInvite))
	m.HandleFunc("DELETE /api/team/invites/{id}", a.adminSession(a.handleDeleteInvite))
	m.HandleFunc("PATCH /api/team/{id}", a.adminSession(a.handleSetRole))
	m.HandleFunc("DELETE /api/team/{id}", a.adminSession(a.handleRemoveMember))
	m.HandleFunc("GET /api/join/{token}", a.handleInviteInfo)
	m.HandleFunc("POST /api/join", csrfOnly(a.handleJoin))
	m.HandleFunc("GET /status", a.handleStatusPage) // public, only when turned on in Settings
	m.HandleFunc("GET /api/deployments/{id}/logs", a.auth(a.handleDeployLogs))
	m.HandleFunc("POST /api/deployments/{id}/rollback", a.auth(a.handleRollback))
	m.HandleFunc("GET /api/metrics/host", a.auth(a.handleHostMetrics))
	m.HandleFunc("GET /api/alerts", a.auth(a.handleAlerts))
	m.HandleFunc("GET /api/backups", a.auth(a.handleAllBackups))
	m.HandleFunc("GET /api/report", a.admin(a.handleReportPreview))
	m.HandleFunc("GET /api/tunnels", a.admin(a.handleServiceTunnels))
	m.HandleFunc("GET /api/services/{id}/tunnel", a.admin(a.handleServiceTunnel))
	m.HandleFunc("POST /api/services/{id}/tunnel", a.admin(a.handleStartServiceTunnel))
	m.HandleFunc("DELETE /api/services/{id}/tunnel", a.admin(a.handleStopServiceTunnel))
	m.HandleFunc("GET /api/services/{id}/connect", a.admin(a.handleConnect))
	m.HandleFunc("GET /api/settings", a.admin(a.handleGetSettings))
	m.HandleFunc("PUT /api/settings", a.admin(a.handlePutSettings))
	m.HandleFunc("POST /api/settings/test-alert", a.admin(a.handleTestAlert))
	m.HandleFunc("POST /api/settings/test-report", a.admin(a.handleTestReport))

	m.HandleFunc("POST /api/login/2fa", csrfOnly(a.handleLogin2FA))
	m.HandleFunc("POST /api/login/recover", csrfOnly(a.handleLoginRecover))
	m.HandleFunc("GET /api/login/recover/{token}", a.handleRecoverLink)
	m.HandleFunc("GET /api/2fa", a.authSession(a.handle2FAStatus))
	m.HandleFunc("POST /api/2fa/setup", a.authSession(a.handle2FASetup))
	m.HandleFunc("POST /api/2fa/enable", a.authSession(a.handle2FAEnable))
	m.HandleFunc("POST /api/2fa/disable", a.authSession(a.handle2FADisable))
	m.HandleFunc("POST /api/2fa/recovery-codes", a.authSession(a.handle2FARecoveryCodes))
	m.HandleFunc("POST /api/services/{id}/explain", a.auth(a.handleExplain))
	m.HandleFunc("POST /api/ai/test", a.admin(a.handleAITest))
	m.HandleFunc("GET /api/tunnel", a.adminSession(a.handleTunnelStatus))
	m.HandleFunc("POST /api/tunnel", a.adminSession(a.handleTunnelStart))
	m.HandleFunc("DELETE /api/tunnel", a.adminSession(a.handleTunnelStop))
	m.HandleFunc("GET /api/external", a.auth(a.handleExternal))
	m.HandleFunc("POST /api/adopt", a.admin(a.handleAdopt))
	m.HandleFunc("POST /api/services/{id}/stop", a.auth(a.handleStop))
	m.HandleFunc("POST /api/services/{id}/start", a.auth(a.handleStart))
	m.HandleFunc("GET /api/logs/search", a.auth(a.handleLogSearch))
	m.HandleFunc("GET /api/passkeys", a.authSession(a.handlePasskeys))
	m.HandleFunc("POST /api/passkeys/register/begin", a.authSession(a.handlePasskeyRegisterBegin))
	m.HandleFunc("POST /api/passkeys/register/finish", a.authSession(a.handlePasskeyRegisterFinish))
	m.HandleFunc("DELETE /api/passkeys/{id}", a.authSession(a.handleDeletePasskey))
	m.HandleFunc("POST /api/passkeys/login/begin", csrfOnly(a.handlePasskeyLoginBegin))
	m.HandleFunc("POST /api/passkeys/login/finish", csrfOnly(a.handlePasskeyLoginFinish))
	m.HandleFunc("GET /api/audit", a.admin(a.handleAudit))
	m.HandleFunc("POST /api/password", a.authSession(a.handleChangePassword))
	m.HandleFunc("GET /api/sessions", a.authSession(a.handleSessions))
	m.HandleFunc("DELETE /api/sessions", a.authSession(a.handleSignOutOthers))
	m.HandleFunc("GET /api/tokens", a.authSession(a.handleTokens))
	m.HandleFunc("POST /api/tokens", a.authSession(a.handleCreateToken))
	m.HandleFunc("DELETE /api/tokens/{id}", a.authSession(a.handleDeleteToken))
	m.HandleFunc("/api/mcp", a.handleMCP) // authenticated by API token
	m.HandleFunc("GET /api/server", a.auth(a.handleServer))
	m.HandleFunc("GET /api/system", a.auth(a.handleSystem))
	m.HandleFunc("GET /api/services/{id}/resources", a.auth(a.handleResources))

	m.HandleFunc("GET /api/github", a.auth(a.handleGitHubStatus))
	m.HandleFunc("DELETE /api/github", a.adminSession(a.handleGitHubDisconnect))
	m.HandleFunc("GET /api/github/manifest", a.adminSession(a.handleGitHubManifest))
	m.HandleFunc("GET /api/github/callback", a.adminSession(a.handleGitHubCallback))
	m.HandleFunc("GET /api/github/installed", a.adminSession(a.handleGitHubInstalled))
	m.HandleFunc("GET /api/github/repos", a.auth(a.handleGitHubRepos))
	m.HandleFunc("POST /api/github/webhook", a.handleGitHubWebhook) // authenticated by HMAC signature

	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { httpError(w, http.StatusNotFound, "not found") })
	m.Handle("/", spa(dist))
	a.api = m
	return securityHeaders(a.auditChanges(m))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; form-action 'self' https://github.com; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		if isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// spa serves the built dashboard; unknown paths fall back to index.html.
func spa(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(dist, p); err == nil {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, dist, "index.html")
	})
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		httpError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func httpError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// serverError logs the detail and shows the user a short message.
func serverError(w http.ResponseWriter, a *App, err error) {
	a.log.Error("request failed", "err", err)
	httpError(w, http.StatusInternalServerError, firstLine(err.Error()))
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (a *App) serviceFromPath(w http.ResponseWriter, r *http.Request) (*Service, bool) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "service not found")
		return nil, false
	}
	s, err := a.service(id)
	if err != nil {
		httpError(w, http.StatusNotFound, "service not found")
		return nil, false
	}
	// An adopted container was made outside the panel, and other things may depend on it, so only
	// an admin may change it.
	if s.IsExternal() && r.Method != http.MethodGet && a.userRole(uidFrom(r)) != roleAdmin {
		httpError(w, http.StatusForbidden, "only an admin can change an adopted container")
		return nil, false
	}
	return s, true
}

// ---- services ----

type serviceView struct {
	*Service
	Kind   string   `json:"kind"`
	Status string   `json:"status"` // last deployment status, or running/stopped
	URLs   []string `json:"urls"`
	Commit string   `json:"commit"`
	Since  int64    `json:"since"`
	Uses   []string `json:"uses"` // services this one references with ${{name.KEY}}
}

func (a *App) view(ctx context.Context, s *Service) serviceView {
	v := serviceView{Service: s, Kind: "app", URLs: []string{}, Uses: []string{}}
	if vars, err := a.env(s.ID); err == nil {
		v.Uses = referencedServices(vars)
	}
	if s.IsDatabase() {
		v.Kind = "database"
	} else if s.IsExternal() {
		// Not behind Caddy: link straight to the port the container publishes.
		if s.Port > 0 {
			host := "localhost"
			if a.cfg.PublicIP != "" {
				host = a.cfg.PublicIP
			}
			v.URLs = append(v.URLs, fmt.Sprintf("http://%s:%d", host, s.Port))
		}
	} else if s.Container != "" {
		for _, h := range a.serviceHosts(s) {
			v.URLs = append(v.URLs, siteURL(h))
		}
	}
	a.db.QueryRow(`SELECT status, commit_sha, created FROM deployments WHERE service_id = ? ORDER BY id DESC LIMIT 1`, s.ID).Scan(&v.Status, &v.Commit, &v.Since)
	if v.Status == "live" || v.Status == "replaced" || v.Status == "" {
		v.Status = "stopped"
		if s.Container != "" && containerRunning(ctx, s.Container) {
			v.Status = "running"
		}
	}
	return v
}

func (a *App) handleServices(w http.ResponseWriter, r *http.Request) {
	services, err := a.services()
	if err != nil {
		serverError(w, a, err)
		return
	}
	out := []serviceView{}
	for _, s := range services {
		out = append(out, a.view(r.Context(), s))
	}
	writeJSON(w, out)
}

func (a *App) handleService(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	writeJSON(w, a.view(r.Context(), s))
}

type serviceInput struct {
	Name      string `json:"name"`
	Source    string `json:"source"`
	Repo      string `json:"repo"`
	Branch    string `json:"branch"`
	Image     string `json:"image"`
	RootDir   string `json:"root_dir"`
	Port      int    `json:"port"`
	Volume    string `json:"volume"`     // persistent folder for apps, e.g. /data
	ProjectID int64  `json:"project_id"` // 0 = the default project
}

func (in *serviceInput) validate() error {
	in.Name = strings.ToLower(strings.TrimSpace(in.Name))
	if !nameRe.MatchString(in.Name) {
		return errors.New("name: 2–32 lowercase letters, digits or dashes, starting with a letter")
	}
	if in.Name == "caddy" || in.Name == "panel" {
		return errors.New("that name is reserved")
	}
	if in.Port < 0 || in.Port > 65535 {
		return errors.New("invalid port")
	}
	if in.Branch != "" && (!branchRe.MatchString(in.Branch) || strings.HasPrefix(in.Branch, "-")) {
		return errors.New("invalid branch")
	}
	if _, err := safeJoin("/x", in.RootDir); err != nil {
		return err
	}
	in.Volume = strings.TrimSpace(in.Volume)
	if err := validVolumePath(in.Volume); err != nil {
		return err
	}
	if _, isDB := dbTemplates[in.Source]; isDB && in.Volume != "" {
		return errors.New("databases already keep their data in a volume")
	}
	switch in.Source {
	case "upload": // the folder is sent afterwards: POST /api/services/{id}/upload
	case "github":
		if !repoRe.MatchString(in.Repo) {
			return errors.New("pick a repository")
		}
	case "git":
		u, err := url.Parse(in.Repo)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return errors.New("enter a public https:// Git URL")
		}
	case "image":
		if !imageRe.MatchString(in.Image) {
			return errors.New("enter an image like nginx:latest or ghcr.io/owner/app:tag")
		}
	default:
		if _, ok := dbTemplates[in.Source]; !ok {
			return errors.New("unknown source")
		}
	}
	return nil
}

func (a *App) handleCreateService(w http.ResponseWriter, r *http.Request) {
	var in serviceInput
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.validate(); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := a.serviceByName(in.Name); err == nil {
		httpError(w, http.StatusConflict, "a service with that name already exists")
		return
	}
	if _, isDB := dbTemplates[in.Source]; !isDB {
		if why := a.nameClash(in.Name); why != "" {
			httpError(w, http.StatusConflict, "can't use the name "+in.Name+": "+why)
			return
		}
	}
	// Without the GitHub App the service could never be built; say so now instead of at the first deploy.
	if in.Source == "github" && a.setting("gh_app_id") == "" {
		httpError(w, http.StatusBadRequest, "GitHub is not connected: choose New → Connect GitHub first, or use source git with a public repository URL")
		return
	}
	if in.Source == "github" && in.Branch == "" {
		in.Branch = "main"
		if repos, err := a.listRepos(r.Context()); err == nil {
			for _, repo := range repos {
				if strings.EqualFold(repo.FullName, in.Repo) {
					in.Branch = repo.DefaultBranch
				}
			}
		}
	}
	if !a.projectExists(in.ProjectID) {
		httpError(w, http.StatusBadRequest, "no such project")
		return
	}
	res, err := a.db.Exec(`INSERT INTO services(name, source, repo, branch, image, root_dir, port, volume, project_id, created) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		in.Name, in.Source, in.Repo, in.Branch, in.Image, in.RootDir, in.Port, in.Volume, in.ProjectID, now())
	if err != nil {
		serverError(w, a, err)
		return
	}
	id, _ := res.LastInsertId()
	s, _ := a.service(id)
	if t, ok := dbTemplates[s.Source]; ok {
		if err := a.setEnv(s.ID, t.vars(dbContainer(s), randomPassword())); err != nil {
			serverError(w, a, err)
			return
		}
	}
	// Apps wait for env vars on the first screen; databases and images start right away.
	if s.IsDatabase() || s.Source == "image" {
		a.deployAs(a.requester(r), s, "created", "")
	}
	writeJSON(w, a.view(r.Context(), s))
}

func (a *App) handleUpdateService(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	var in struct {
		Branch     *string  `json:"branch"`
		RootDir    *string  `json:"root_dir"`
		Port       *int     `json:"port"`
		Domain     *string  `json:"domain"`
		Image      *string  `json:"image"`
		AutoDeploy *bool    `json:"autodeploy"`
		CPU        *float64 `json:"cpu"`
		Memory     *int     `json:"memory"`
		Volume     *string  `json:"volume"`
		Notify     *string  `json:"notify"`
		CheckPath  *string  `json:"check_path"`
		Previews   *bool    `json:"previews"`
		Predeploy  *string  `json:"predeploy"`
		StartCmd   *string  `json:"start_cmd"`
		BuildCmd   *string  `json:"build_cmd"`
		ProjectID  *int64   `json:"project_id"`
		X          *float64 `json:"x"`
		Y          *float64 `json:"y"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if s.IsExternal() && (in.Branch != nil || in.RootDir != nil || in.Port != nil || in.Domain != nil || in.Image != nil || in.AutoDeploy != nil || in.Volume != nil) {
		httpError(w, http.StatusBadRequest, "for an adopted container only CPU and memory limits can be changed here")
		return
	}
	if in.CPU != nil {
		if *in.CPU < 0 || *in.CPU > maxCPU {
			httpError(w, http.StatusBadRequest, "CPU limit must be 0 to 64 cores")
			return
		}
		s.CPU = *in.CPU
	}
	if in.Memory != nil {
		if *in.Memory != 0 && (*in.Memory < minMemoryMB || *in.Memory > maxMemoryMB) {
			httpError(w, http.StatusBadRequest, "memory limit must be 0 or 16 MB to 1 TB")
			return
		}
		// Docker takes any limit, then kills a service that already uses more, over and over.
		if used := a.memoryNow(s.ID); *in.Memory != 0 && used > int64(*in.Memory)<<20 {
			httpError(w, http.StatusBadRequest, fmt.Sprintf("%s uses %d MB right now; a lower memory limit would get it killed", s.Name, (used>>20)+1))
			return
		}
		s.Memory = *in.Memory
	}
	if in.X != nil && in.Y != nil {
		s.X, s.Y = clamp(*in.X, -canvasLimit, canvasLimit), clamp(*in.Y, -canvasLimit, canvasLimit)
	}
	if in.Branch != nil {
		if !branchRe.MatchString(*in.Branch) || strings.HasPrefix(*in.Branch, "-") {
			httpError(w, http.StatusBadRequest, "invalid branch")
			return
		}
		s.Branch = *in.Branch
	}
	if in.RootDir != nil {
		if _, err := safeJoin("/x", *in.RootDir); err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.RootDir = *in.RootDir
	}
	if in.Port != nil {
		if *in.Port < 0 || *in.Port > 65535 {
			httpError(w, http.StatusBadRequest, "invalid port")
			return
		}
		s.Port = *in.Port
	}
	if in.Domain != nil {
		d := strings.ToLower(strings.TrimSpace(*in.Domain))
		if d != "" && !validHost(d) {
			httpError(w, http.StatusBadRequest, "invalid domain")
			return
		}
		if by := a.hostUser(d, s.ID); by != "" {
			httpError(w, http.StatusConflict, d+" is already used by "+by)
			return
		}
		s.Domain = d
	}
	if in.Image != nil {
		if s.Source != "image" || !imageRe.MatchString(*in.Image) {
			httpError(w, http.StatusBadRequest, "invalid image")
			return
		}
		s.Image = *in.Image
	}
	if in.AutoDeploy != nil {
		s.AutoDeploy = *in.AutoDeploy
	}
	if in.Volume != nil {
		v := strings.TrimSpace(*in.Volume)
		if s.IsDatabase() {
			httpError(w, http.StatusBadRequest, "databases already keep their data in a volume")
			return
		}
		if err := validVolumePath(v); err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Volume = v
	}
	if in.Notify != nil {
		rule := *in.Notify
		if rule == "all" {
			rule = notifyAll
		}
		if !validNotifyRule(rule) {
			httpError(w, http.StatusBadRequest, "alerts rule is all, failures or off")
			return
		}
		s.Notify = rule
	}
	if in.Previews != nil {
		if s.Source != "github" || s.ParentID != 0 {
			httpError(w, http.StatusBadRequest, "pull request previews are for services deployed from GitHub")
			return
		}
		s.Previews = *in.Previews
	}
	if in.CheckPath != nil {
		p := strings.TrimSpace(*in.CheckPath)
		if p != "" && (s.IsDatabase() || s.IsExternal()) {
			httpError(w, http.StatusBadRequest, "uptime checks are for apps with a public address")
			return
		}
		if err := validCheckPath(p); err != nil {
			httpError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.CheckPath = p
	}
	for _, c := range []struct {
		in  *string
		out *string
	}{{in.Predeploy, &s.Predeploy}, {in.StartCmd, &s.StartCmd}, {in.BuildCmd, &s.BuildCmd}} {
		if c.in == nil {
			continue
		}
		v := strings.TrimSpace(*c.in)
		if v != "" && (s.IsDatabase() || s.IsExternal()) {
			httpError(w, http.StatusBadRequest, "commands are for apps deployed here")
			return
		}
		if len(v) > 2000 || strings.ContainsAny(v, "\x00\n\r") {
			httpError(w, http.StatusBadRequest, "a command is one line of up to 2000 characters")
			return
		}
		*c.out = v
	}
	if in.BuildCmd != nil && s.BuildCmd != "" && s.Source == "image" {
		httpError(w, http.StatusBadRequest, "an image is already built; there is no build command")
		return
	}
	if in.ProjectID != nil && *in.ProjectID != s.ProjectID {
		if s.IsExternal() || s.ParentID != 0 || !a.projectExists(*in.ProjectID) {
			httpError(w, http.StatusBadRequest, "this service can't be moved there")
			return
		}
		if err := a.movable(s, *in.ProjectID); err != nil {
			httpError(w, http.StatusConflict, err.Error())
			return
		}
		if err := a.moveService(r.Context(), s, *in.ProjectID); err != nil {
			serverError(w, a, err)
			return
		}
		s.ProjectID = *in.ProjectID
	}
	_, err := a.db.Exec(`UPDATE services SET predeploy=?, start_cmd=?, build_cmd=?, branch=?, root_dir=?, port=?, domain=?, image=?, autodeploy=?, cpu=?, memory=?, volume=?, notify=?, check_path=?, previews=?, x=?, y=? WHERE id=?`,
		s.Predeploy, s.StartCmd, s.BuildCmd, s.Branch, s.RootDir, s.Port, s.Domain, s.Image, s.AutoDeploy, s.CPU, s.Memory, s.Volume, s.Notify, s.CheckPath, s.Previews, s.X, s.Y, s.ID)
	if err != nil {
		serverError(w, a, err)
		return
	}
	if in.Domain != nil || in.ProjectID != nil {
		if err := a.reloadProxy(r.Context()); err != nil {
			serverError(w, a, err)
			return
		}
	}
	if (in.CPU != nil || in.Memory != nil) && s.Container != "" && containerRunning(r.Context(), s.Container) {
		if err := applyLimits(r.Context(), s); err != nil {
			a.log.Warn("live limit update failed", "service", s.Name, "err", err)
			// Saved, but say so: "Saved" while the old limit still holds would mislead.
			httpError(w, http.StatusConflict, "Saved, but the running container kept its old limits ("+firstLine(err.Error())+"). Redeploy to apply them.")
			return
		}
	}
	writeJSON(w, a.view(r.Context(), s))
}

// memoryNow is a service's memory use in its latest sample from the last few minutes, or 0.
func (a *App) memoryNow(id int64) int64 {
	var mem int64
	a.db.QueryRow(`SELECT mem FROM metrics WHERE target = CAST(? AS TEXT) AND ts >= ? ORDER BY ts DESC LIMIT 1`, id, time.Now().Add(-3*time.Minute).Unix()).Scan(&mem)
	return mem
}

// applyLimits changes CPU and memory limits of the running container without a restart.
// Docker cannot lift a memory limit in place, so removing one waits for the next deploy.
func applyLimits(ctx context.Context, s *Service) error {
	args := []string{"update", "--cpus", strconv.FormatFloat(s.CPU, 'f', 2, 64)}
	if s.Memory > 0 {
		m := strconv.Itoa(s.Memory) + "m"
		args = append(args, "--memory", m, "--memory-swap", m)
	}
	_, err := docker(ctx, append(args, s.Container)...)
	return err
}

const (
	maxCPU      = 64
	minMemoryMB = 16 // Docker refuses less than 6 MB; below 16 MB nothing useful runs
	maxMemoryMB = 1 << 20
	canvasLimit = 100000
)

func clamp(v, lo, hi float64) float64 { return max(lo, min(hi, v)) }

// referencedServices lists the service names used in ${{name.KEY}} references, sorted and unique.
func referencedServices(vars map[string]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range vars {
		for _, m := range refRe.FindAllStringSubmatch(v, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				out = append(out, m[1])
			}
		}
	}
	sort.Strings(out)
	return out
}

func (a *App) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	a.deleteService(r.Context(), s)
	w.WriteHeader(http.StatusNoContent)
}

// ---- env ----

func (a *App) handleGetEnv(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	vars, err := a.env(s.ID)
	if err != nil {
		serverError(w, a, err)
		return
	}
	// A read-only token watches; it never sees secrets. Full tokens and the dashboard see values.
	if a.readOnly(r) {
		vars = maskSecrets(vars)
	}
	writeJSON(w, vars)
}

func (a *App) handlePutEnv(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	if s.IsExternal() {
		httpError(w, http.StatusConflict, "an adopted container keeps the variables it was started with; change them where it was created")
		return
	}
	var vars map[string]string
	if !readJSON(w, r, &vars) {
		return
	}
	if len(vars) > 500 {
		httpError(w, http.StatusBadRequest, "too many variables")
		return
	}
	for k, v := range vars {
		if !envKeyRe.MatchString(k) {
			httpError(w, http.StatusBadRequest, "invalid variable name: "+k)
			return
		}
		if len(v) > 64<<10 {
			httpError(w, http.StatusBadRequest, k+" is too long")
			return
		}
	}
	if _, err := resolveRefs(vars, func(svc, key string) (string, bool) {
		o, err := a.serviceByName(svc)
		if err != nil || o.ProjectID != s.ProjectID {
			return "", false
		}
		ov, _ := a.env(o.ID)
		_, ok := ov[key]
		return "", ok
	}); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.setEnv(s.ID, vars); err != nil {
		serverError(w, a, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- deploys ----

func (a *App) handleDeploy(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	id, err := a.deployAs(a.requester(r), s, "manual", "")
	if err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, map[string]int64{"deployment": id})
}

func (a *App) handleRestart(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	if s.Container == "" {
		httpError(w, http.StatusConflict, "not deployed yet")
		return
	}
	a.markStopping(s.Container)
	if _, err := docker(r.Context(), "restart", s.Container); err != nil {
		serverError(w, a, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) handleRollback(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	var sid int64
	var image string
	if err := a.db.QueryRow(`SELECT service_id, image FROM deployments WHERE id = ?`, id).Scan(&sid, &image); err != nil || image == "" {
		httpError(w, http.StatusNotFound, "this deployment has no image to roll back to")
		return
	}
	if _, err := docker(r.Context(), "image", "inspect", image); err != nil {
		httpError(w, http.StatusGone, "that image was cleaned up")
		return
	}
	s, err := a.service(sid)
	if err != nil {
		httpError(w, http.StatusNotFound, "service not found")
		return
	}
	newID, err := a.deployAs(a.requester(r), s, fmt.Sprintf("rollback to #%d", id), image)
	if err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, map[string]int64{"deployment": newID})
}

type deploymentView struct {
	ID       int64  `json:"id"`
	Status   string `json:"status"`
	Commit   string `json:"commit"`
	Message  string `json:"message"`
	Image    string `json:"image"`
	Created  int64  `json:"created"`
	Finished int64  `json:"finished"`
}

func (a *App) handleDeployments(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	out, err := a.recentDeployments(s.ID, 30)
	if err != nil {
		serverError(w, a, err)
		return
	}
	writeJSON(w, out)
}

func (a *App) recentDeployments(serviceID int64, limit int) ([]deploymentView, error) {
	rows, err := a.db.Query(`SELECT id, status, commit_sha, message, image, created, finished FROM deployments WHERE service_id = ? ORDER BY id DESC LIMIT ?`, serviceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []deploymentView{}
	for rows.Next() {
		var d deploymentView
		rows.Scan(&d.ID, &d.Status, &d.Commit, &d.Message, &d.Image, &d.Created, &d.Finished)
		out = append(out, d)
	}
	return out, rows.Err()
}

// deployLogTail returns the last lines of a deployment's build log.
func (a *App) deployLogTail(id int64, n int) string {
	b, err := os.ReadFile(a.deployLogPath(id))
	if err != nil {
		return ""
	}
	return lastLines(string(b), n)
}

// ---- logs (Server-Sent Events) ----

func sse(w http.ResponseWriter) (func(string), bool) {
	fl, ok := w.(http.Flusher)
	if !ok {
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	return func(line string) {
		data, _ := json.Marshal(line)
		fmt.Fprintf(w, "data: %s\n\n", data)
		fl.Flush()
	}, true
}

// handleDeployLogs tails a deploy log until the deployment finishes.
func (a *App) handleDeployLogs(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	send, ok := sse(w)
	if !ok {
		httpError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var partial string
	for {
		if f == nil {
			f, _ = os.Open(a.deployLogPath(id))
		}
		if f != nil {
			buf := make([]byte, 32<<10)
			for {
				n, err := f.Read(buf)
				if n > 0 {
					lines := strings.Split(partial+string(buf[:n]), "\n")
					partial = lines[len(lines)-1]
					for _, l := range lines[:len(lines)-1] {
						send(strings.TrimRight(l, "\r"))
					}
				}
				if err != nil {
					break
				}
			}
		}
		var status string
		a.db.QueryRow(`SELECT status FROM deployments WHERE id = ?`, id).Scan(&status)
		if status != "queued" && status != "building" && status != "deploying" {
			if partial != "" {
				send(partial)
			}
			fmt.Fprintf(w, "event: done\ndata: %q\n\n", status)
			w.(http.Flusher).Flush()
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// handleRuntimeLogs streams `docker logs -f` for the live container.
func (a *App) handleRuntimeLogs(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	if s.Container == "" {
		httpError(w, http.StatusConflict, "not deployed yet")
		return
	}
	send, ok := sse(w)
	if !ok {
		httpError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	pr, pw := io.Pipe()
	cmd := exec.CommandContext(r.Context(), "docker", "logs", "-f", "--tail", "300", "--timestamps", s.Container)
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		send("could not read logs: " + err.Error())
		return
	}
	go func() { cmd.Wait(); pw.Close() }()
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		send(sc.Text())
	}
}

// ---- metrics, alerts, overview ----

func (a *App) handleServiceMetrics(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	pts, err := a.series(strconv.FormatInt(s.ID, 10), r.URL.Query().Get("range"))
	if err != nil {
		serverError(w, a, err)
		return
	}
	writeJSON(w, pts)
}

func (a *App) handleHostMetrics(w http.ResponseWriter, r *http.Request) {
	pts, err := a.series("host", r.URL.Query().Get("range"))
	if err != nil {
		serverError(w, a, err)
		return
	}
	writeJSON(w, pts)
}

type alertView struct {
	ID      int64  `json:"id"`
	TS      int64  `json:"ts"`
	Kind    string `json:"kind"`
	Service int64  `json:"service_id"`
	Message string `json:"message"`
}

func (a *App) recentAlerts(limit int) []alertView {
	out := []alertView{}
	rows, err := a.db.Query(`SELECT id, ts, kind, service_id, message FROM alerts ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var v alertView
		rows.Scan(&v.ID, &v.TS, &v.Kind, &v.Service, &v.Message)
		out = append(out, v)
	}
	return out
}

func (a *App) handleAlerts(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, a.recentAlerts(500))
}

func (a *App) handleOverview(w http.ResponseWriter, r *http.Request) {
	var p point
	a.db.QueryRow(`SELECT ts, cpu, mem, mem_limit, net_rx, net_tx, disk, disk_total FROM metrics WHERE target = 'host' ORDER BY ts DESC LIMIT 1`).
		Scan(&p.T, &p.CPU, &p.Mem, &p.MemLimit, &p.NetRx, &p.NetTx, &p.Disk, &p.DiskTot)
	panel := ""
	if h := a.panelHost(); h != "" {
		panel = siteURL(h)
	}
	writeJSON(w, map[string]any{
		"host":      p,
		"alerts":    a.recentAlerts(5),
		"panel_url": panel,
		"github":    a.setting("gh_app_id") != "",
		"email":     a.setting("smtp_host") != "" && a.setting("alert_to") != "",
	})
}

// ---- backups ----

func (a *App) handleBackups(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	rows, err := a.db.Query(`SELECT id, file, size, status, created, note, offsite, tested, test_result FROM backups WHERE service_id = ? ORDER BY id DESC`, s.ID)
	if err != nil {
		serverError(w, a, err)
		return
	}
	defer rows.Close()
	type bv struct {
		ID      int64  `json:"id"`
		File    string `json:"file"`
		Size    int64  `json:"size"`
		Status  string `json:"status"`
		Created int64  `json:"created"`
		Note    string `json:"note"`
		Offsite string `json:"offsite"` // '' (not copied), ok, or the upload error
		Tested  int64  `json:"tested"`  // when a restore test last ran; 0 = never
		Result  string `json:"test_result"`
	}
	out := []bv{}
	for rows.Next() {
		var b bv
		rows.Scan(&b.ID, &b.File, &b.Size, &b.Status, &b.Created, &b.Note, &b.Offsite, &b.Tested, &b.Result)
		out = append(out, b)
	}
	writeJSON(w, out)
}

func (a *App) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if _, err := a.backup(ctx, s, "manual"); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/services/{id}/backups/{backup}/restore
func (a *App) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	bid, err := strconv.ParseInt(r.PathValue("backup"), 10, 64)
	if err != nil {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 60*time.Minute)
	defer cancel()
	if err := a.restore(ctx, s, bid); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]string{"status": "restored", "note": "the data from before the restore was backed up first"})
}

func (a *App) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	if a.readOnly(r) { // a dump holds every row and password hash: not for a watch-only token
		httpError(w, http.StatusForbidden, "downloading a backup needs a full-access token")
		return
	}
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	var file string
	var serviceID int64
	if err := a.db.QueryRow(`SELECT file, service_id FROM backups WHERE id = ? AND status = 'ok'`, id).Scan(&file, &serviceID); err != nil {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	// The panel's own backup holds the key to every secret: only an admin's browser gets it.
	if _, isToken := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); serviceID == 0 && (isToken || a.userRole(uidFrom(r)) != roleAdmin) {
		httpError(w, http.StatusForbidden, "only an admin can download the panel backup, from the dashboard")
		return
	}
	name := filepath.Base(file)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, filepath.Join(a.cfg.DataDir, "backups", name))
}

// ---- settings ----

var plainSettings = []string{"base_domain", "panel_domain", "acme_email", "smtp_host", "smtp_port", "smtp_user", "alert_from", "alert_to", "daily_report", "ai_url", "ai_model",
	"s3_endpoint", "s3_region", "s3_bucket", "s3_prefix", "s3_access_key", "telegram_chat", "status_page", "status_title", "freeze"}
var secretSettings = []string{"smtp_pass", "webhook_url", "ai_key", "s3_secret", "telegram_token", "slack_webhook", "discord_webhook"}

func (a *App) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	for _, k := range plainSettings {
		out[k] = a.setting(k)
	}
	for _, k := range secretSettings {
		out[k+"_set"] = a.setting(k) != "" // never send secrets back to the browser
	}
	out["public_ip"] = a.cfg.PublicIP
	writeJSON(w, out)
}

func (a *App) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in map[string]string
	if !readJSON(w, r, &in) {
		return
	}
	allowed := map[string]bool{}
	for _, k := range append(append([]string{}, plainSettings...), secretSettings...) {
		allowed[k] = true
	}
	for k, v := range in {
		v = strings.TrimSpace(v)
		if !allowed[k] || len(v) > 2000 {
			httpError(w, http.StatusBadRequest, "invalid setting: "+k)
			return
		}
		switch k {
		case "base_domain", "panel_domain", "smtp_host":
			v = strings.ToLower(v)
			if v != "" && !validHost(v) {
				httpError(w, http.StatusBadRequest, "invalid hostname: "+v)
				return
			}
		case "smtp_port":
			if n, err := strconv.Atoi(v); v != "" && (err != nil || n < 1 || n > 65535) {
				httpError(w, http.StatusBadRequest, "invalid SMTP port")
				return
			}
		case "webhook_url":
			if v != "" && !validWebhook(v) {
				httpError(w, http.StatusBadRequest, "invalid webhook URL")
				return
			}
		case "telegram_token":
			if v != "" && !telegramTokenRe.MatchString(v) {
				httpError(w, http.StatusBadRequest, "Telegram bot token looks like 123456789:ABC… (from @BotFather)")
				return
			}
		case "telegram_chat":
			if v != "" && !telegramChatRe.MatchString(v) {
				httpError(w, http.StatusBadRequest, "Telegram chat is a number like -1001234567890, or @channelname")
				return
			}
		case "slack_webhook":
			if v != "" && !validSlackWebhook(v) {
				httpError(w, http.StatusBadRequest, "Slack webhook must start with https://hooks.slack.com/services/")
				return
			}
		case "discord_webhook":
			if v != "" && !validDiscordWebhook(v) {
				httpError(w, http.StatusBadRequest, "Discord webhook must start with https://discord.com/api/webhooks/")
				return
			}
		case "freeze":
			if _, err := parseFreeze(v); err != nil {
				httpError(w, http.StatusBadRequest, err.Error())
				return
			}
		case "status_page":
			if v != "" && v != "on" {
				httpError(w, http.StatusBadRequest, "status_page is on or empty")
				return
			}
		case "status_title":
			if len(v) > 80 || strings.ContainsFunc(v, unicode.IsControl) {
				httpError(w, http.StatusBadRequest, "status page title is one line, at most 80 characters")
				return
			}
		case "s3_endpoint":
			if v != "" && !validS3Endpoint(v) {
				httpError(w, http.StatusBadRequest, "storage endpoint must be an https URL with no path, e.g. https://<account>.r2.cloudflarestorage.com")
				return
			}
		case "s3_bucket":
			if v != "" && !bucketRe.MatchString(v) {
				httpError(w, http.StatusBadRequest, "invalid bucket name")
				return
			}
		case "s3_region", "s3_prefix", "s3_access_key":
			if strings.ContainsAny(v, " \t\n\\?#") || len(v) > 200 {
				httpError(w, http.StatusBadRequest, "invalid "+strings.ReplaceAll(k, "_", " "))
				return
			}
		case "ai_url":
			if v != "" && !validAIURL(v) {
				httpError(w, http.StatusBadRequest, "AI endpoint must be an http(s) URL, e.g. http://host.docker.internal:11434/v1")
				return
			}
		}
		in[k] = v
	}
	panelDomain, baseDomain := a.setting("panel_domain"), a.setting("base_domain")
	newPanel, newBase := panelDomain, baseDomain
	if v, ok := in["panel_domain"]; ok {
		newPanel = v
	}
	if v, ok := in["base_domain"]; ok {
		newBase = v
	}
	if newPanel != panelDomain || newBase != baseDomain {
		if err := a.domainClash(newPanel, newBase); err != nil {
			httpError(w, http.StatusConflict, err.Error())
			return
		}
	}
	for k, v := range in {
		var err error
		if slices.Contains(secretSettings, k) {
			err = a.setSecretSetting(k, v)
		} else {
			err = a.setSetting(k, v)
		}
		if err != nil {
			serverError(w, a, err)
			return
		}
	}
	if err := a.reloadProxy(r.Context()); err != nil {
		a.log.Error("proxy reload after settings", "err", err)
	}
	a.handleGetSettings(w, r)
}

func (a *App) handleTestAlert(w http.ResponseWriter, r *http.Request) {
	msg := "Test alert from OSS Railway"
	results := a.sendAll("[OSS Railway] "+msg, msg+". Alerts are working.")
	if len(results) == 0 {
		httpError(w, http.StatusBadRequest, "add a channel first")
		return
	}
	var failed []string
	for _, res := range results {
		if res.Err != "" {
			failed = append(failed, res.Channel+": "+res.Err)
		}
	}
	if len(failed) > 0 {
		httpError(w, http.StatusBadGateway, strings.Join(failed, "; "))
		return
	}
	writeJSON(w, results)
}

// GET /api/report: today's report as it would be sent, without sending it.
func (a *App) handleReportPreview(w http.ResponseWriter, r *http.Request) {
	subject, body := a.report(24 * time.Hour)
	writeJSON(w, map[string]any{
		"subject":   subject,
		"body":      body,
		"on":        a.setting("daily_report") != "off",
		"email":     a.setting("smtp_host") != "" && a.setting("alert_to") != "",
		"last_sent": a.setting("last_report_day"),
	})
}

func (a *App) handleTestReport(w http.ResponseWriter, r *http.Request) {
	subject, body := a.report(24 * time.Hour)
	if a.setting("smtp_host") == "" {
		writeJSON(w, map[string]string{"subject": subject, "body": body})
		return
	}
	if err := a.sendEmail(subject, body); err != nil {
		httpError(w, http.StatusBadGateway, "email failed: "+firstLine(err.Error()))
		return
	}
	writeJSON(w, map[string]string{"subject": subject, "body": body})
}
