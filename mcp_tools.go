package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// More MCP tools for agents. Each one runs the same API handler the dashboard uses, inside this
// process and as the token's owner, so validation, limits and the read-only check are identical.
// There is deliberately no tool that deletes a service or a volume.

type toolArgs struct {
	Name       string            `json:"name"`
	Lines      int               `json:"lines"`
	Query      string            `json:"query"`
	Range      string            `json:"range"`
	Source     string            `json:"source"`
	Image      string            `json:"image"`
	Repo       string            `json:"repo"`
	Branch     string            `json:"branch"`
	Port       int               `json:"port"`
	Vars       map[string]string `json:"vars"`
	Unset      []string          `json:"unset"`
	CPU        *float64          `json:"cpu"`
	MemoryMB   *int              `json:"memory_mb"`
	Containers []string          `json:"containers"`
	Project    string            `json:"project"`
	Deployment int64             `json:"deployment"`
	Volume     *string           `json:"volume"`
	Backup     int64             `json:"backup"`
	Job        string            `json:"job"`
	Schedule   *string           `json:"schedule"`
	Command    *string           `json:"command"`
	Enabled    *bool             `json:"enabled"`
	Template   string            `json:"template"`
	Path       *string           `json:"path"`
	Alerts     *string           `json:"alerts"`
	YAML       string            `json:"yaml"`
	Create     bool              `json:"create"`
	Previews   *bool             `json:"previews"`
	HealthPath *string           `json:"health_path"`
	Predeploy  *string           `json:"predeploy_command"`
	StartCmd   *string           `json:"start_command"`
	BuildCmd   *string           `json:"build_command"`
}

func prop(kind, description string) map[string]any {
	return map[string]any{"type": kind, "description": description}
}

func toolSchema(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

var serviceName = prop("string", "Service name")

var controlTools = []mcpTool{
	{Name: "list_env", Description: "Variable names of a service. Values are never shown, except ${{service.KEY}} references.", InputSchema: nameArg()},
	{Name: "search_logs", Description: "Search the stored logs of every service, or one service, for a word or phrase. Newest first.", InputSchema: toolSchema([]string{"query"}, map[string]any{
		"query": prop("string", "Words to find"), "name": prop("string", "Limit to one service (optional)"), "lines": prop("integer", "How many hits, 1-200 (default 50)")})},
	{Name: "metrics", Description: "CPU, memory, network and disk over time for one service, or for the whole server when name is left out.", InputSchema: toolSchema(nil, map[string]any{
		"name": prop("string", "Service name (optional; the server when omitted)"), "range": prop("string", "1h, 24h or 7d (default 1h)")})},
	{Name: "alerts", Description: "Recent alerts: crashes, out-of-memory, failed deploys, full disk.", InputSchema: toolSchema(nil, map[string]any{})},
	{Name: "list_external", Description: "Containers on this machine that OSS Railway did not create, and whether each is adopted.", InputSchema: toolSchema(nil, map[string]any{})},
	{Name: "list_backups", Description: "Backups of a database service.", InputSchema: nameArg()},
	{Name: "list_cron_jobs", Description: "Cron jobs of an app: schedule, command, next run and the result of the last runs.", InputSchema: nameArg()},
	{Name: "list_templates", Description: "One-click app templates (n8n, Uptime Kuma, Umami, Ghost, Vaultwarden, Gitea) and the services each creates.", InputSchema: toolSchema(nil, map[string]any{})},
	{Name: "uptime", Description: "Uptime checks: whether each checked app answers on its public address, response time, and percent up over 24 hours, 7 and 30 days. One app with name, or all checked apps.", InputSchema: toolSchema(nil, map[string]any{
		"name": prop("string", "Service name (optional; all checked apps when omitted)")})},
	{Name: "panel_version", Description: "The panel's version, the newest release, and whether an update is available. Updating is done from the dashboard.", InputSchema: toolSchema(nil, map[string]any{})},
	{Name: "system_info", Description: "The server's configuration: OS, kernel, CPU model and cores, memory, swap, disk, uptime, load, and the Docker, Caddy, Railpack and panel versions.", InputSchema: toolSchema(nil, map[string]any{})},

	{Name: "create_service", Description: "Create a service. source is one of: git (public repo URL in repo), github (owner/name in repo), image (image), postgres, mysql, redis, mongo. Databases and images start at once; for repos set variables, then call deploy.", InputSchema: toolSchema([]string{"name", "source"}, map[string]any{
		"name": prop("string", "2-32 lowercase letters, digits or dashes"), "source": prop("string", "git, github, image, postgres, mysql, redis or mongo"),
		"repo": prop("string", "Repository URL (git) or owner/name (github)"), "branch": prop("string", "Branch (optional)"),
		"image": prop("string", "Docker image, for source image"), "port": prop("integer", "Port the app listens on (optional)"),
		"volume": prop("string", "Persistent folder inside the app, e.g. /data; survives redeploys (optional)")}), write: true},
	{Name: "set_env", Description: "Set or remove variables of a service. Values may reference others, like ${{db.DATABASE_URL}}. Takes effect on the next deploy or restart.", InputSchema: toolSchema([]string{"name"}, map[string]any{
		"name": serviceName, "vars": prop("object", "Variables to set, as KEY: value"), "unset": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Variable names to remove"}}), write: true},
	{Name: "stop", Description: "Stop a service's container. It is not reported as a crash.", InputSchema: nameArg(), write: true},
	{Name: "start", Description: "Start a stopped service.", InputSchema: nameArg(), write: true},
	{Name: "rollback", Description: "Redeploy an earlier build. Without a deployment id, the previous one is used.", InputSchema: toolSchema([]string{"name"}, map[string]any{
		"name": serviceName, "deployment": prop("integer", "Deployment id from service_status (optional)")}), write: true},
	{Name: "set_limits", Description: "Set CPU cores and memory (MB) limits, applied live. 0 removes a limit.", InputSchema: toolSchema([]string{"name"}, map[string]any{
		"name": serviceName, "cpu": prop("number", "CPU cores, 0 to 64"), "memory_mb": prop("integer", "Memory in MB, 0 or 16 and up")}), write: true},
	{Name: "adopt", Description: "Bring containers that were already running under OSS Railway's logs, metrics and alerts, without changing them. Give container names or a Compose project.", InputSchema: toolSchema(nil, map[string]any{
		"containers": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Container names from list_external"}, "project": prop("string", "Compose project name")}), write: true},
	{Name: "create_backup", Description: "Back up a database (Postgres, MySQL, Redis, MongoDB) or an app's volume now.", InputSchema: nameArg(), write: true},
	{Name: "restore_backup", Description: "Replace a service's data with one of its backups (ids from list_backups). The current data is backed up first, so a restore can be undone by restoring that newer backup.", InputSchema: toolSchema([]string{"name", "backup"}, map[string]any{
		"name": serviceName, "backup": prop("integer", "Backup id from list_backups")}), write: true},
	{Name: "set_cron_job", Description: "Create or change a cron job of an app. It runs the command with sh -c in a new container of the app's live image, with its variables and volume. Schedule is standard cron (minute hour day month weekday, e.g. */15 * * * * or 0 3 * * *) or @hourly/@daily/@weekly. Set enabled false to pause it.", InputSchema: toolSchema([]string{"name", "job"}, map[string]any{
		"name": serviceName, "job": prop("string", "Job name, 2-32 lowercase letters, digits or dashes"),
		"schedule": prop("string", "Cron schedule (needed when creating)"), "command": prop("string", "Shell command (needed when creating)"), "enabled": prop("boolean", "false pauses the job")}), write: true},
	{Name: "run_cron_job", Description: "Run a cron job now and return its output when it finishes (waits up to 2 minutes).", InputSchema: toolSchema([]string{"name", "job"}, map[string]any{
		"name": serviceName, "job": prop("string", "Job name")}), write: true},
	{Name: "create_from_template", Description: "Create and deploy an app from a template, with its database, volume and variables wired. The database starts first; the app follows when it is ready.", InputSchema: toolSchema([]string{"template"}, map[string]any{
		"template": prop("string", "Template id from list_templates"), "name": prop("string", "Name for the app (default: the template id); its database is <name>-db")}), write: true},
	{Name: "set_uptime_check", Description: "Check an app's public address every minute (GET, through HTTPS); two failures in a row send a down alert. Give the path to request, e.g. / or /health, or empty to stop checking.", InputSchema: toolSchema([]string{"name", "path"}, map[string]any{
		"name": serviceName, "path": prop("string", "Path starting with /, or empty to turn the check off")}), write: true},
	{Name: "set_alerts", Description: "Which alerts of a service are sent by email, Telegram, Slack, Discord and webhook: all, failures (crash loops, out of memory, down, failed deploys, backups and cron jobs) or off. Alerts are always listed in the dashboard.", InputSchema: toolSchema([]string{"name", "alerts"}, map[string]any{
		"name": serviceName, "alerts": prop("string", "all, failures or off")}), write: true},
	{Name: "import_compose", Description: "Import a docker-compose.yml: each service with an image becomes a service with its variables, port and one persistent folder; apps reach each other by their Compose names. Without create it only returns the plan (what would be created, skipped, and notes); with create true it creates and deploys them in depends_on order.", InputSchema: toolSchema([]string{"yaml"}, map[string]any{
		"yaml": prop("string", "The docker-compose.yml contents"), "create": prop("boolean", "true to create and deploy; default false returns the plan only")}), write: true},
	{Name: "set_previews", Description: "Turn pull request previews on or off for a GitHub service. With previews on, every pull request from a branch of the same repository is deployed as <name>-pr-<number>, and removed when the pull request closes. Previews get none of this service's variables except those named PREVIEW_X, which arrive as X. Pull requests from forks are never built.", InputSchema: toolSchema([]string{"name", "previews"}, map[string]any{
		"name": serviceName, "previews": prop("boolean", "true to deploy a preview of each pull request")}), write: true},
	{Name: "set_deploy_settings", Description: "How an app is built, started and checked: health_path (a new version takes traffic only once it answers), predeploy_command (runs first, such as migrations; a failure stops the deploy), start_command and build_command. An empty string clears a setting. Takes effect on the next deploy.", InputSchema: toolSchema([]string{"name"}, map[string]any{
		"name": serviceName, "health_path": prop("string", "e.g. /health"), "predeploy_command": prop("string", "e.g. npm run migrate"), "start_command": prop("string", "e.g. node server.js"), "build_command": prop("string", "e.g. npm run build")}), write: true},
	{Name: "cancel_deploy", Description: "Stop a service's running or waiting deployment. The version now serving stays.", InputSchema: nameArg(), write: true},
	{Name: "set_volume", Description: "Give an app a persistent folder (e.g. /data) that keeps its files across deploys, or remove it with an empty path. Takes effect on the next deploy.", InputSchema: toolSchema([]string{"name", "volume"}, map[string]any{
		"name": serviceName, "volume": prop("string", "Absolute folder inside the container, or empty to remove")}), write: true},
}

func requiresName(t mcpTool) bool {
	req, _ := t.InputSchema["required"].([]string)
	return slices.Contains(req, "name")
}

// apiCall runs one API request in-process with the caller's token and returns the JSON body.
func (a *App) apiCall(ctx context.Context, bearer, method, path string, body any) (json.RawMessage, error) {
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, in)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	a.api.ServeHTTP(rec, req)
	if rec.Code >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(rec.Body.Bytes(), &e)
		if e.Error == "" {
			e.Error = http.StatusText(rec.Code)
		}
		return nil, errors.New(e.Error)
	}
	if rec.Body.Len() == 0 {
		return json.RawMessage(`{"ok":true}`), nil
	}
	return rec.Body.Bytes(), nil
}

func servicePath(s *Service, tail string) string {
	return "/api/services/" + strconv.FormatInt(s.ID, 10) + tail
}

// callControlTool handles the tools above. s is nil when no service name was given.
func (a *App) callControlTool(ctx context.Context, name, bearer string, args toolArgs, s *Service) (any, error) {
	switch name {
	case "set_deploy_settings":
		body := map[string]any{}
		for key, v := range map[string]*string{"check_path": args.HealthPath, "predeploy": args.Predeploy, "start_cmd": args.StartCmd, "build_cmd": args.BuildCmd} {
			if v != nil {
				body[key] = *v
			}
		}
		if len(body) == 0 {
			return nil, errors.New("give at least one setting")
		}
		return a.apiCall(ctx, bearer, "PATCH", servicePath(s, ""), body)
	case "cancel_deploy":
		deps, err := a.recentDeployments(s.ID, 1)
		if err != nil || len(deps) == 0 {
			return nil, errors.New("no deployments yet")
		}
		return a.apiCall(ctx, bearer, "POST", "/api/deployments/"+strconv.FormatInt(deps[0].ID, 10)+"/cancel", nil)
	case "list_env":
		vars, err := a.env(s.ID)
		if err != nil {
			return nil, err
		}
		return maskSecrets(vars), nil
	case "search_logs":
		q := url.Values{"q": {args.Query}}
		if s != nil {
			q.Set("service", strconv.FormatInt(s.ID, 10))
		}
		raw, err := a.apiCall(ctx, bearer, "GET", "/api/logs/search?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var hits []json.RawMessage
		if err := json.Unmarshal(raw, &hits); err != nil {
			return nil, err
		}
		n := args.Lines
		if n <= 0 {
			n = 50
		}
		return hits[:min(n, len(hits), 200)], nil
	case "metrics":
		path := "/api/metrics/host?range=" + url.QueryEscape(args.Range)
		if s != nil {
			path = servicePath(s, "/metrics?range="+url.QueryEscape(args.Range))
		}
		raw, err := a.apiCall(ctx, bearer, "GET", path, nil)
		if err != nil {
			return nil, err
		}
		var pts []point
		if err := json.Unmarshal(raw, &pts); err != nil {
			return nil, err
		}
		return thin(pts, 24), nil
	case "alerts":
		return a.apiCall(ctx, bearer, "GET", "/api/alerts", nil)
	case "list_external":
		return a.apiCall(ctx, bearer, "GET", "/api/external", nil)
	case "list_backups":
		return a.apiCall(ctx, bearer, "GET", servicePath(s, "/backups"), nil)
	case "list_cron_jobs":
		jobs, err := a.cronJobs(s.ID)
		if err != nil {
			return nil, err
		}
		out := []map[string]any{}
		for _, j := range jobs {
			raw, _ := a.apiCall(ctx, bearer, "GET", "/api/cron/"+strconv.FormatInt(j.ID, 10)+"/runs", nil)
			var runs []cronRun
			json.Unmarshal(raw, &runs)
			for i := range runs {
				runs[i].Output = tail(runs[i].Output, 2000)
			}
			out = append(out, map[string]any{"job": j, "runs": runs[:min(3, len(runs))]})
		}
		return out, nil
	case "set_cron_job":
		body := map[string]any{"name": args.Job}
		if args.Schedule != nil {
			body["schedule"] = *args.Schedule
		}
		if args.Command != nil {
			body["command"] = *args.Command
		}
		if args.Enabled != nil {
			body["enabled"] = *args.Enabled
		}
		if j := a.cronByName(s.ID, args.Job); j != nil {
			return a.apiCall(ctx, bearer, "PATCH", "/api/cron/"+strconv.FormatInt(j.ID, 10), body)
		}
		return a.apiCall(ctx, bearer, "POST", servicePath(s, "/cron"), body)
	case "run_cron_job":
		j := a.cronByName(s.ID, args.Job)
		if j == nil {
			return nil, errors.New("no cron job named " + args.Job + "; see list_cron_jobs")
		}
		raw, err := a.apiCall(ctx, bearer, "POST", "/api/cron/"+strconv.FormatInt(j.ID, 10)+"/run", nil)
		if err != nil {
			return nil, err
		}
		var started struct {
			Run int64 `json:"run"`
		}
		json.Unmarshal(raw, &started)
		var r cronRun
		poll(ctx, 2*time.Minute, func() bool {
			a.db.QueryRow(`SELECT id, started, finished, status, exit_code, output, trigger FROM cron_runs WHERE id = ?`, started.Run).Scan(&r.ID, &r.Started, &r.Finished, &r.Status, &r.ExitCode, &r.Output, &r.Trigger)
			return r.Status != "" && r.Status != "running"
		})
		r.Output = tail(r.Output, 8000)
		return r, nil
	case "list_templates":
		return a.apiCall(ctx, bearer, "GET", "/api/templates", nil)
	case "create_from_template":
		return a.apiCall(ctx, bearer, "POST", "/api/templates/"+url.PathEscape(args.Template), map[string]string{"name": args.Name})
	case "system_info":
		si := a.systemInfo(ctx)
		return map[string]any{
			"hostname": si.Hostname, "os": si.OS, "kernel": si.Kernel, "arch": si.Arch,
			"cpu":    strings.TrimSpace(strconv.Itoa(si.CPUs) + " cores " + si.CPUModel),
			"memory": human(si.Memory), "swap": human(si.SwapUsed) + " of " + human(si.Swap),
			"disk": human(si.DiskUsed) + " of " + human(si.Disk), "uptime": (time.Duration(si.Uptime) * time.Second).String(),
			"load": si.Load, "docker": si.Docker, "storage_driver": si.StorageDriver, "containers": si.Containers, "images": si.Images,
			"panel": si.Panel, "caddy": si.Caddy, "railpack": si.Railpack,
			"public_ip": si.PublicIP, "panel_domain": si.PanelDomain, "base_domain": si.BaseDomain,
		}, nil

	case "create_service":
		in := serviceInput{Name: args.Name, Source: args.Source, Repo: args.Repo, Branch: args.Branch, Image: args.Image, Port: args.Port}
		if args.Volume != nil {
			in.Volume = *args.Volume
		}
		return a.apiCall(ctx, bearer, "POST", "/api/services", in)
	case "set_env":
		vars, err := a.env(s.ID)
		if err != nil {
			return nil, err
		}
		for _, k := range args.Unset {
			delete(vars, k)
		}
		for k, v := range args.Vars {
			vars[k] = v
		}
		if _, err := a.apiCall(ctx, bearer, "PUT", servicePath(s, "/env"), vars); err != nil {
			return nil, err
		}
		return map[string]any{"status": "saved", "variables": len(vars), "next": "call deploy or restart to apply"}, nil
	case "stop", "start":
		return a.apiCall(ctx, bearer, "POST", servicePath(s, "/"+name), nil)
	case "rollback":
		id := args.Deployment
		if id == 0 {
			deps, err := a.recentDeployments(s.ID, 10)
			if err != nil {
				return nil, err
			}
			for _, d := range deps {
				if d.Status == "replaced" && d.Image != "" {
					id = d.ID
					break
				}
			}
			if id == 0 {
				return nil, errors.New("no earlier build to roll back to")
			}
		}
		return a.apiCall(ctx, bearer, "POST", "/api/deployments/"+strconv.FormatInt(id, 10)+"/rollback", nil)
	case "set_limits":
		if args.CPU == nil && args.MemoryMB == nil {
			return nil, errors.New("give cpu, memory_mb or both")
		}
		return a.apiCall(ctx, bearer, "PATCH", servicePath(s, ""), map[string]any{"cpu": args.CPU, "memory": args.MemoryMB})
	case "adopt":
		return a.apiCall(ctx, bearer, "POST", "/api/adopt", map[string]any{"containers": args.Containers, "project": args.Project})
	case "create_backup":
		if _, err := a.apiCall(ctx, bearer, "POST", servicePath(s, "/backups"), nil); err != nil {
			return nil, err
		}
		return a.apiCall(ctx, bearer, "GET", servicePath(s, "/backups"), nil)
	case "restore_backup":
		if args.Backup == 0 {
			return nil, errors.New("give the backup id from list_backups")
		}
		return a.apiCall(ctx, bearer, "POST", servicePath(s, "/backups/"+strconv.FormatInt(args.Backup, 10)+"/restore"), nil)
	case "uptime":
		if s != nil {
			return a.uptimeStats(s), nil
		}
		out := []uptimeStats{}
		for _, c := range a.checkedServices() {
			st := a.uptimeStats(c)
			st.Days = nil // 30 numbers per app is noise for an agent; the percentages say it
			out = append(out, st)
		}
		return out, nil
	case "panel_version":
		raw, err := a.apiCall(ctx, bearer, "GET", "/api/panel", nil)
		if err != nil {
			return nil, err
		}
		var p map[string]any
		json.Unmarshal(raw, &p)
		delete(p, "backups")
		return p, nil
	case "set_uptime_check":
		if args.Path == nil {
			return nil, errors.New("give path: / or /health, or empty to stop checking")
		}
		if _, err := a.apiCall(ctx, bearer, "PATCH", servicePath(s, ""), map[string]any{"check_path": *args.Path}); err != nil {
			return nil, err
		}
		if *args.Path == "" {
			return map[string]string{"status": "uptime check off"}, nil
		}
		s.CheckPath = *args.Path
		return map[string]string{"status": "checking every minute", "url": a.checkURL(s)}, nil
	case "set_alerts":
		if args.Alerts == nil {
			return nil, errors.New("give alerts: all, failures or off")
		}
		rule := *args.Alerts
		if rule == "all" {
			rule = notifyAll
		}
		if _, err := a.apiCall(ctx, bearer, "PATCH", servicePath(s, ""), map[string]any{"notify": rule}); err != nil {
			return nil, err
		}
		return map[string]string{"status": "saved", "alerts": *args.Alerts}, nil
	case "import_compose":
		return a.apiCall(ctx, bearer, "POST", "/api/compose", map[string]any{"yaml": args.YAML, "create": args.Create})
	case "set_previews":
		if args.Previews == nil {
			return nil, errors.New("give previews: true or false")
		}
		if _, err := a.apiCall(ctx, bearer, "PATCH", servicePath(s, ""), map[string]any{"previews": *args.Previews}); err != nil {
			return nil, err
		}
		return map[string]any{"status": "saved", "previews": *args.Previews, "note": "the GitHub App must send Pull request events; apps connected before this version need that event turned on in the app's settings on GitHub"}, nil
	case "set_volume":
		if args.Volume == nil {
			return nil, errors.New("give volume: a folder like /data, or empty to remove it")
		}
		if _, err := a.apiCall(ctx, bearer, "PATCH", servicePath(s, ""), map[string]any{"volume": *args.Volume}); err != nil {
			return nil, err
		}
		return map[string]string{"status": "saved", "volume": *args.Volume, "next": "call deploy to apply"}, nil
	}
	return nil, errors.New("unknown tool: " + name)
}

func (a *App) cronByName(serviceID int64, name string) *cronJob {
	var id int64
	if a.db.QueryRow(`SELECT id FROM cron_jobs WHERE service_id = ? AND name = ?`, serviceID, strings.ToLower(name)).Scan(&id) != nil {
		return nil
	}
	j, _ := a.cronJob(id)
	return j
}

// tail keeps the last n bytes of long output, which is where errors are.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// maskSecrets hides every value except one that is exactly a ${{service.KEY}} reference, which holds
// no secret itself. A value that mixes a reference with other text may hide a password, so it is hidden.
func maskSecrets(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		out[k] = "(hidden)"
		if v != "" && refRe.FindString(v) == v {
			out[k] = v
		}
	}
	return out
}

// thin keeps at most n evenly spaced points so a chart does not flood the agent's context.
func thin(pts []point, n int) []point {
	if len(pts) <= n {
		return pts
	}
	out := make([]point, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, pts[i*(len(pts)-1)/(n-1)])
	}
	return out
}

// auditTarget names what a write tool acted on, for the audit log.
func auditTarget(args toolArgs) string {
	switch {
	case args.Name != "":
		return args.Name
	case args.Project != "":
		return args.Project
	}
	return strings.Join(args.Containers, ",")
}
