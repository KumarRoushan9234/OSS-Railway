package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// A shell inside a service's container, for an admin signed in to the dashboard (never a token).
// Output streams to the browser as Server-Sent Events and each line typed is a POST, so it needs
// no WebSocket. What is typed is never stored or logged; opening a terminal is audited.

const (
	maxTerminals = 5
	terminalIdle = 30 * time.Minute
	maxInput     = 4 << 10
)

type terminal struct {
	user int64
	conn io.ReadWriteCloser
	out  chan []byte // closed when the shell ends
	idle *time.Timer

	mu       sync.Mutex
	watching bool
}

type terminals struct {
	mu   sync.Mutex
	open map[string]*terminal
}

// execShell starts a shell with a terminal in the container and returns its input and output.
func (e *engine) execShell(ctx context.Context, container string) (io.ReadWriteCloser, error) {
	resp, err := e.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(container)+"/exec", map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true, "Env": []string{"TERM=dumb"},
		"Cmd": []string{"sh", "-c", "command -v bash >/dev/null && exec bash --noediting || exec sh"},
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return nil, engineError(resp)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.ID == "" {
		return nil, errors.New("docker: could not start a shell")
	}
	req, err := http.NewRequest(http.MethodPost, e.base+"/exec/"+url.PathEscape(out.ID)+"/start", jsonBody(map[string]bool{"Detach": false, "Tty": true}))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	stream, err := e.client.Do(req) // no context: the shell outlives this request
	if err != nil {
		return nil, fmt.Errorf("cannot reach Docker: %w", err)
	}
	conn, ok := stream.Body.(io.ReadWriteCloser)
	if stream.StatusCode != http.StatusSwitchingProtocols || !ok {
		defer stream.Body.Close()
		return nil, engineError(stream)
	}
	return conn, nil
}

func (a *App) openTerminal(ctx context.Context, user int64, container string) (string, error) {
	e, err := a.dockerEngine()
	if err != nil {
		return "", err
	}
	a.term.mu.Lock()
	defer a.term.mu.Unlock()
	if len(a.term.open) >= maxTerminals {
		return "", errors.New("too many open terminals; close one first")
	}
	conn, err := e.execShell(ctx, container)
	if err != nil {
		return "", err
	}
	id := randomToken(16)
	t := &terminal{user: user, conn: conn, out: make(chan []byte, 256)}
	t.idle = time.AfterFunc(terminalIdle, func() { a.closeTerminal(id) })
	if a.term.open == nil {
		a.term.open = map[string]*terminal{}
	}
	a.term.open[id] = t
	go func() {
		buf := make([]byte, 4<<10)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				select {
				case t.out <- append([]byte(nil), buf[:n]...):
				case <-time.After(time.Minute): // nobody is reading
					err = io.ErrClosedPipe
				}
			}
			if err != nil {
				close(t.out)
				return
			}
		}
	}()
	return id, nil
}

// terminal returns the caller's own open terminal.
func (a *App) terminal(id string, user int64) *terminal {
	a.term.mu.Lock()
	defer a.term.mu.Unlock()
	if t := a.term.open[id]; t != nil && t.user == user {
		return t
	}
	return nil
}

func (a *App) closeTerminal(id string) {
	a.term.mu.Lock()
	t := a.term.open[id]
	delete(a.term.open, id)
	a.term.mu.Unlock()
	if t != nil {
		t.idle.Stop()
		t.conn.Close()
	}
}

// POST /api/services/{id}/terminal
func (a *App) handleOpenTerminal(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	if s.Container == "" || !containerRunning(r.Context(), s.Container) {
		httpError(w, http.StatusConflict, s.Name+" is not running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	id, err := a.openTerminal(ctx, uidFrom(r), s.Container)
	if err != nil {
		httpError(w, http.StatusConflict, firstLine(err.Error()))
		return
	}
	writeJSON(w, map[string]string{"session": id})
}

// GET /api/terminal/{session}: the shell's output, until it ends or the page leaves.
func (a *App) handleTerminalOutput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("session")
	t := a.terminal(id, uidFrom(r))
	if t == nil {
		httpError(w, http.StatusNotFound, "that terminal is closed")
		return
	}
	t.mu.Lock()
	if t.watching {
		t.mu.Unlock()
		httpError(w, http.StatusConflict, "that terminal is open elsewhere")
		return
	}
	t.watching = true
	t.mu.Unlock()
	send, ok := sse(w)
	if !ok {
		httpError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	defer a.closeTerminal(id)
	send("")
	for {
		select {
		case <-r.Context().Done():
			return
		case b, open := <-t.out:
			if !open {
				fmt.Fprint(w, "event: done\ndata: \"closed\"\n\n")
				w.(http.Flusher).Flush()
				return
			}
			send(string(b))
		}
	}
}

// POST /api/terminal/{session} {input}
func (a *App) handleTerminalInput(w http.ResponseWriter, r *http.Request) {
	t := a.terminal(r.PathValue("session"), uidFrom(r))
	if t == nil {
		httpError(w, http.StatusNotFound, "that terminal is closed")
		return
	}
	var in struct {
		Input string `json:"input"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.Input) > maxInput {
		httpError(w, http.StatusBadRequest, "too much at once")
		return
	}
	t.idle.Reset(terminalIdle)
	if _, err := io.WriteString(t.conn, in.Input); err != nil {
		httpError(w, http.StatusConflict, "the shell has ended")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/terminal/{session}
func (a *App) handleCloseTerminal(w http.ResponseWriter, r *http.Request) {
	if a.terminal(r.PathValue("session"), uidFrom(r)) != nil {
		a.closeTerminal(r.PathValue("session"))
	}
	w.WriteHeader(http.StatusNoContent)
}
