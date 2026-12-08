package main

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Uptime checks: every minute, each app with a check path gets a GET on its public address,
// through Caddy, so HTTPS and routing are checked along with the app. Two failures in a row
// send a "down" alert, the first success after that an "up" one. The status page shows the
// results to anyone, when it is turned on.

const uptimeSchema = `
CREATE TABLE IF NOT EXISTS uptime_checks (
  service_id INTEGER NOT NULL,
  ts INTEGER NOT NULL,
  ok INTEGER NOT NULL,
  ms INTEGER NOT NULL,           -- response time
  code INTEGER NOT NULL,         -- HTTP status, 0 when there was no answer
  error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS uptime_checks_service_ts ON uptime_checks(service_id, ts);
`

const (
	uptimeKeep    = 31 * 24 * time.Hour
	uptimeTimeout = 15 * time.Second
	downAfter     = 2 // failed checks in a row before "down" is sent; one can be a blip
	uptimeDays    = 30
	maxParallel   = 8
)

// uptimeDial sends every check to Caddy on the same port (80 or 443), whatever the hostname
// resolves to: the panel may not be able to reach its own public IP from inside Docker.
var uptimeDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, network, net.JoinHostPort(caddyContainer, port))
}

func validCheckPath(p string) error {
	if p == "" {
		return nil
	}
	if !strings.HasPrefix(p, "/") || len(p) > 200 || strings.ContainsFunc(p, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) || strings.Contains(p, "#") {
		return errors.New("uptime check path starts with / and has no spaces, e.g. / or /health")
	}
	return nil
}

func (a *App) checkURL(s *Service) string {
	return siteURL(a.serviceHosts(s)[0]) + s.CheckPath
}

var (
	uptimeRunning atomic.Bool // a round still going when the next minute starts is not doubled
	downMu        sync.Mutex
	downCount     = map[int64]int{}
	downSince     = map[int64]time.Time{}
)

func (a *App) runUptimeChecks(ctx context.Context) {
	if !uptimeRunning.CompareAndSwap(false, true) {
		return
	}
	defer uptimeRunning.Store(false)
	services, err := a.services()
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, maxParallel)
	for _, s := range services {
		if s.CheckPath == "" || s.IsDatabase() || s.IsExternal() {
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			a.recordCheck(s, checkOnce(ctx, a.checkURL(s)))
		}()
	}
	wg.Wait()
}

type checkResult struct {
	ok   bool
	ms   int
	code int
	err  string
}

func checkOnce(ctx context.Context, target string) checkResult {
	client := &http.Client{
		Timeout:       uptimeTimeout,
		Transport:     &http.Transport{DialContext: uptimeDial, TLSHandshakeTimeout: 10 * time.Second, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // a redirect is an answer
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return checkResult{err: "invalid address"}
	}
	req.Header.Set("User-Agent", "OSS Railway uptime check")
	start := time.Now()
	resp, err := client.Do(req)
	ms := int(time.Since(start).Milliseconds())
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		msg := firstLine(err.Error())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return checkResult{ms: ms, err: msg}
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	r := checkResult{ok: resp.StatusCode < 400, ms: ms, code: resp.StatusCode}
	if !r.ok {
		r.err = resp.Status
	}
	return r
}

func (a *App) recordCheck(s *Service, r checkResult) {
	a.db.Exec(`INSERT INTO uptime_checks(service_id, ts, ok, ms, code, error) VALUES(?, ?, ?, ?, ?, ?)`, s.ID, now(), r.ok, r.ms, r.code, r.err)
	downMu.Lock()
	failed := downCount[s.ID]
	since := downSince[s.ID]
	if r.ok {
		delete(downCount, s.ID)
		delete(downSince, s.ID)
	} else {
		downCount[s.ID] = failed + 1
		if failed == 0 {
			downSince[s.ID] = time.Now()
		}
	}
	downMu.Unlock()
	switch {
	case !r.ok && failed+1 == downAfter:
		a.notify("down", s.ID, fmt.Sprintf("%s is down: %s (%s)", s.Name, r.err, a.checkURL(s)))
	case r.ok && failed >= downAfter:
		a.notify("up", s.ID, fmt.Sprintf("%s is back up after %s", s.Name, time.Since(since).Round(time.Minute)))
	}
}

// uptimeStats is what the dashboard, the API and MCP show for one app.
type uptimeStats struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	URL     string    `json:"url"`
	Up      *bool     `json:"up"` // nil before the first check
	Checked int64     `json:"checked"`
	Ms      int       `json:"ms"`
	Code    int       `json:"code"`
	Error   string    `json:"error"`
	Day     *float64  `json:"day"` // percent up over 24 hours, 7 and 30 days; nil = no checks
	Week    *float64  `json:"week"`
	Month   *float64  `json:"month"`
	Days    []float64 `json:"days"` // the last 30 days, oldest first; -1 = no checks that day
}

func (a *App) uptimeStats(s *Service) uptimeStats {
	st := uptimeStats{Name: s.Name, Path: s.CheckPath, Days: make([]float64, uptimeDays)}
	if s.CheckPath != "" {
		st.URL = a.checkURL(s)
	}
	var ok bool
	if a.db.QueryRow(`SELECT ts, ok, ms, code, error FROM uptime_checks WHERE service_id = ? ORDER BY ts DESC LIMIT 1`, s.ID).
		Scan(&st.Checked, &ok, &st.Ms, &st.Code, &st.Error) == nil {
		st.Up = &ok
	}
	n := time.Now().Add(time.Second) // windows end after this second, so a check made now counts
	st.Day = a.uptimePercent(s.ID, n.Add(-24*time.Hour), n)
	st.Week = a.uptimePercent(s.ID, n.Add(-7*24*time.Hour), n)
	st.Month = a.uptimePercent(s.ID, n.Add(-uptimeDays*24*time.Hour), n)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, n.Location())
	for i := range uptimeDays {
		day := today.AddDate(0, 0, i-uptimeDays+1)
		st.Days[i] = -1
		if p := a.uptimePercent(s.ID, day, day.AddDate(0, 0, 1)); p != nil {
			st.Days[i] = *p
		}
	}
	return st
}

func (a *App) uptimePercent(serviceID int64, from, to time.Time) *float64 {
	var total, up int
	a.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(ok), 0) FROM uptime_checks WHERE service_id = ? AND ts >= ? AND ts < ?`,
		serviceID, from.Unix(), to.Unix()).Scan(&total, &up)
	if total == 0 {
		return nil
	}
	p := 100 * float64(up) / float64(total)
	return &p
}

// GET /api/services/{id}/uptime
func (a *App) handleUptime(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	writeJSON(w, a.uptimeStats(s))
}

// checkedServices are the apps with an uptime check, by name.
func (a *App) checkedServices() []*Service {
	services, _ := a.services()
	var out []*Service
	for _, s := range services {
		if s.CheckPath != "" && !s.IsDatabase() && !s.IsExternal() {
			out = append(out, s)
		}
	}
	return out
}

// GET /status: the public status page. Only names and up/down are shown, never addresses.
func (a *App) handleStatusPage(w http.ResponseWriter, r *http.Request) {
	if a.setting("status_page") != "on" {
		http.NotFound(w, r)
		return
	}
	type row struct {
		Name  string
		Up    bool
		Known bool
		Month string
		Days  []dayBar
	}
	var rows []row
	down := 0
	for _, s := range a.checkedServices() {
		st := a.uptimeStats(s)
		rw := row{Name: s.Name, Known: st.Up != nil, Up: st.Up != nil && *st.Up, Month: "–"}
		if st.Month != nil {
			rw.Month = formatPercent(*st.Month)
		}
		if rw.Known && !rw.Up {
			down++
		}
		today := time.Now()
		for i, p := range st.Days {
			day := today.AddDate(0, 0, i-uptimeDays+1).Format("Jan 2")
			rw.Days = append(rw.Days, dayBar{Title: day + barLabel(p), Level: barLevel(p)})
		}
		rows = append(rows, rw)
	}
	title := a.setting("status_title")
	if title == "" {
		title = "Status"
	}
	summary := "All systems up"
	switch {
	case len(rows) == 0:
		summary = "Nothing is monitored yet"
	case down == 1:
		summary = "1 service is down"
	case down > 1:
		summary = fmt.Sprintf("%d services are down", down)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	statusTemplate.Execute(w, map[string]any{"Title": title, "Summary": summary, "Down": down > 0, "Rows": rows, "Updated": time.Now().Format("15:04 MST")})
}

type dayBar struct {
	Title string
	Level string // up, partial, down or none
}

func formatPercent(p float64) string {
	if p == 100 {
		return "100%"
	}
	return fmt.Sprintf("%.2f%%", p)
}

func barLabel(p float64) string {
	if p < 0 {
		return ": no data"
	}
	return ": " + formatPercent(p)
}

func barLevel(p float64) string {
	switch {
	case p < 0:
		return "none"
	case p >= 99.5:
		return "up"
	case p >= 90:
		return "partial"
	}
	return "down"
}

var statusTemplate = template.Must(template.New("status").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="refresh" content="60"><title>{{.Title}}</title>
<style>
:root{--bg:#fafafa;--fg:#18181b;--muted:#71717a;--line:#e4e4e7;--card:#fff;--up:#16a34a;--partial:#d97706;--down:#dc2626;--none:#e4e4e7}
@media (prefers-color-scheme:dark){:root{--bg:#0b0b0c;--fg:#f4f4f5;--muted:#a1a1aa;--line:#27272a;--card:#141416;--none:#27272a}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:720px;margin:0 auto;padding:64px 16px}
h1{font-size:24px;line-height:1.2;margin:0 0 24px;letter-spacing:-.01em}
.summary{display:flex;align-items:center;gap:12px;padding:16px;border:1px solid var(--line);border-radius:12px;background:var(--card);font-weight:600;margin-bottom:32px}
.dot{width:10px;height:10px;border-radius:50%;background:var(--up);flex:none}.dot.down{background:var(--down)}.dot.none{background:var(--muted)}
ul{list-style:none;margin:0;padding:0;border:1px solid var(--line);border-radius:12px;background:var(--card)}
li{padding:16px;border-top:1px solid var(--line)}li:first-child{border-top:0}
.row{display:flex;align-items:center;gap:8px;margin-bottom:12px}.name{font-weight:600;flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis}
.pct{color:var(--muted);font-size:14px;font-variant-numeric:tabular-nums}
.bars{display:flex;gap:2px;height:32px}.bars span{flex:1;border-radius:2px;background:var(--none)}
.bars .up{background:var(--up)}.bars .partial{background:var(--partial)}.bars .down{background:var(--down)}
.scale{display:flex;justify-content:space-between;color:var(--muted);font-size:12px;margin-top:8px}
footer{color:var(--muted);font-size:12px;margin-top:24px}
</style></head><body><main>
<h1>{{.Title}}</h1>
<div class="summary"><span class="dot{{if .Down}} down{{else if not .Rows}} none{{end}}"></span>{{.Summary}}</div>
{{if .Rows}}<ul>{{range .Rows}}<li>
<div class="row"><span class="dot{{if not .Known}} none{{else if not .Up}} down{{end}}"></span><span class="name">{{.Name}}</span><span class="pct">{{.Month}}</span></div>
<div class="bars">{{range .Days}}<span class="{{.Level}}" title="{{.Title}}"></span>{{end}}</div>
<div class="scale"><span>30 days ago</span><span>Today</span></div>
</li>{{end}}</ul>{{end}}
<footer>Updated {{.Updated}}</footer>
</main></body></html>
`))
