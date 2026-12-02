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
	{Name: "system_info", Description: "The server's configuration: OS, kernel, CPU model and cores, memory, swap, disk, uptime, load, and the Docker, Caddy, Railpack and panel versions.", InputSchema: toolSchema(nil, map[string]any{})},

	{Name: "create_service", Description: "Create a service. source is one of: git (public repo URL in repo), github (owner/name in repo), image (image), postgres, mysql, redis, mongo. Databases and images start at once; for repos set variables, then call deploy.", InputSchema: toolSchema([]string{"name", "source"}, map[string]any{
		"name": prop("string", "2-32 lowercase letters, digits or dashes"), "source": prop("string", "git, github, image, postgres, mysql, redis or mongo"),
		"repo": prop("string", "Repository URL (git) or owner/name (github)"), "branch": prop("string", "Branch (optional)"),
		"image": prop("string", "Docker image, for source image"), "port": prop("integer", "Port the app listens on (optional)")}), write: true},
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
	{Name: "create_backup", Description: "Back up a Postgres or MySQL service now.", InputSchema: nameArg(), write: true},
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
		return a.apiCall(ctx, bearer, "POST", "/api/services", serviceInput{Name: args.Name, Source: args.Source, Repo: args.Repo, Branch: args.Branch, Image: args.Image, Port: args.Port})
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
		return a.apiCall(ctx, bearer, "POST", servicePath(s, "/backups"), nil)
	}
	return nil, errors.New("unknown tool: " + name)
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
