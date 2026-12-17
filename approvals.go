package main

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Two ways a deploy waits for a person:
//   - it was asked for with a token marked "needs approval" (an AI agent). Such a token can read
//     and ask for deploys, and nothing else.
//   - it would change a running app during a freeze window. Only a deploy started by an admin in
//     the dashboard goes straight through.

// requester is who asked for a deploy. The zero value is nobody in particular: a push or import.
type requester struct {
	adminBrowser  bool // an admin clicking in the dashboard
	needsApproval bool // an agent token
}

func (a *App) requester(r *http.Request) requester {
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return requester{needsApproval: a.needsApproval(bearer)}
	}
	return requester{adminBrowser: a.userRole(a.userFromRequest(r)) == roleAdmin}
}

func (a *App) needsApproval(token string) bool {
	var v bool
	a.db.QueryRow(`SELECT approval FROM api_tokens WHERE token_hash = ?`, sha256Hex(token)).Scan(&v)
	return v
}

// holdReason says why a deploy of s by by must wait; "" means run it now.
func (a *App) holdReason(s *Service, by requester) string {
	switch {
	case by.needsApproval:
		return "asked by an agent"
	case by.adminBrowser, s.IsDatabase(), s.Container == "": // nothing running yet, nothing to protect
		return ""
	case a.frozen(time.Now()):
		return "freeze window"
	}
	return ""
}

// allowedWithApproval is all a needs-approval token may send besides reading.
func allowedWithApproval(r *http.Request) bool {
	if r.Method == http.MethodGet {
		return !strings.HasSuffix(r.URL.Path, "/connect") // a connection is network access to the service
	}
	return r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/deploy") || strings.HasSuffix(r.URL.Path, "/rollback"))
}

const approvalRefusal = "this token can only read and ask for deploys; make other changes in the dashboard"

// ---- freeze windows ----

// window is a weekly span in minutes since Sunday 00:00, server time. from > to wraps the week.
type window struct{ from, to int }

var windowRe = regexp.MustCompile(`^(sun|mon|tue|wed|thu|fri|sat) (\d{1,2}):(\d{2}) *- *(sun|mon|tue|wed|thu|fri|sat) (\d{1,2}):(\d{2})$`)

var weekdays = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// parseFreeze reads windows like "Fri 18:00 - Mon 09:00", separated by commas.
func parseFreeze(v string) ([]window, error) {
	var out []window
	bad := errors.New("freeze windows look like Fri 18:00 - Mon 09:00, separated by commas")
	for _, part := range strings.Split(strings.ToLower(v), ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		m := windowRe.FindStringSubmatch(part)
		if m == nil {
			return nil, bad
		}
		minute := func(day, hour, min string) (int, bool) {
			h, _ := strconv.Atoi(hour)
			n, _ := strconv.Atoi(min)
			return weekdays[day]*24*60 + h*60 + n, h < 24 && n < 60
		}
		from, ok1 := minute(m[1], m[2], m[3])
		to, ok2 := minute(m[4], m[5], m[6])
		if !ok1 || !ok2 || from == to {
			return nil, bad
		}
		out = append(out, window{from, to})
	}
	return out, nil
}

func inWindows(ws []window, t time.Time) bool {
	m := int(t.Weekday())*24*60 + t.Hour()*60 + t.Minute()
	for _, w := range ws {
		if w.from < w.to && m >= w.from && m < w.to || w.from > w.to && (m >= w.from || m < w.to) {
			return true
		}
	}
	return false
}

func (a *App) frozen(t time.Time) bool {
	ws, _ := parseFreeze(a.setting("freeze"))
	return inWindows(ws, t)
}

// ---- deciding ----

// POST /api/deployments/{id}/approve
func (a *App) handleApprove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	var sid int64
	var image string
	if a.db.QueryRow(`SELECT service_id, image FROM deployments WHERE id = ? AND status = 'pending'`, id).Scan(&sid, &image) != nil {
		httpError(w, http.StatusNotFound, "nothing is waiting under that id")
		return
	}
	a.mu.Lock()
	busy := a.building[sid]
	a.mu.Unlock()
	if busy {
		httpError(w, http.StatusConflict, errDeployRunning.Error())
		return
	}
	a.setDeployStatus(id, "queued", "")
	if err := a.startDeployment(id, sid, image); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, map[string]int64{"deployment": id})
}

// POST /api/deployments/{id}/cancel: stops a running deploy, or turns down a waiting one.
func (a *App) handleCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	if err := a.cancelDeployment(id); err != nil {
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
