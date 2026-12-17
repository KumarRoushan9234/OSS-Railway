package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Two ways to reach one service without a domain:
//   - a public tunnel: a Cloudflare quick tunnel (ossr-tunnel-<id>) gives one app its own
//     https://<words>.trycloudflare.com address. Like setting a domain, it only exposes that app.
//   - a local connection: the desktop app opens a port on your computer and every connection to it
//     is carried here over one upgraded HTTPS request (Upgrade: ossr-tcp) to the service's private
//     port, so you can open a database in a desktop client without publishing it.

func serviceTunnelName(id int64) string { return "ossr-tunnel-" + strconv.FormatInt(id, 10) }

type serviceTunnel struct {
	ServiceID int64  `json:"service_id"`
	Name      string `json:"name"`
	Running   bool   `json:"running"`
	URL       string `json:"url"`
	Ready     bool   `json:"ready"`
}

// target is the host and port a service answers on inside the Docker network. Apps use their network
// alias (the service name), which follows every redeploy; databases keep one container.
func target(s *Service) (string, int) {
	if t, ok := dbTemplates[s.Source]; ok {
		return s.Container, t.port
	}
	if alias := networkAlias(s); alias != "" && !s.IsExternal() {
		return alias, s.Port
	}
	return s.Container, s.Port
}

func (a *App) serviceTunnelStatus(ctx context.Context, s *Service) serviceTunnel {
	st := serviceTunnel{ServiceID: s.ID, Name: s.Name}
	st.Running = containerRunning(ctx, serviceTunnelName(s.ID))
	if !st.Running {
		return st
	}
	logs, _ := dockerCombined(ctx, "logs", serviceTunnelName(s.ID))
	st.URL = quickURLRe.FindString(logs)
	st.Ready = st.URL != "" && resolves(ctx, st.URL)
	return st
}

// GET /api/services/{id}/tunnel
func (a *App) handleServiceTunnel(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	writeJSON(w, a.serviceTunnelStatus(r.Context(), s))
}

// POST /api/services/{id}/tunnel starts a quick tunnel to the app's port.
func (a *App) handleStartServiceTunnel(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	host, port := target(s)
	if s.IsDatabase() {
		httpError(w, http.StatusBadRequest, "a public tunnel is for websites; connect to a database from the desktop app instead")
		return
	}
	if port == 0 || host == "" {
		httpError(w, http.StatusBadRequest, "set the port "+s.Name+" listens on, then deploy it")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	name := serviceTunnelName(s.ID)
	removeContainerQuiet(ctx, name)
	_, err := docker(ctx, "run", "-d", "--name", name, "--restart", "unless-stopped",
		"--network", a.network(s.ProjectID), "--label", "ossr.role=tunnel", "--label", "ossr.tunnel="+strconv.FormatInt(s.ID, 10),
		"--log-opt", "max-size=1m", tunnelImage, "tunnel", "--no-autoupdate", "--url", "http://"+net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		serverError(w, a, err)
		return
	}
	// A quick tunnel prints its address within a few seconds.
	deadline := time.Now().Add(30 * time.Second)
	st := a.serviceTunnelStatus(ctx, s)
	for st.URL == "" && time.Now().Before(deadline) {
		time.Sleep(time.Second)
		st = a.serviceTunnelStatus(ctx, s)
	}
	writeJSON(w, st)
}

// DELETE /api/services/{id}/tunnel
func (a *App) handleStopServiceTunnel(w http.ResponseWriter, r *http.Request) {
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	removeContainerQuiet(r.Context(), serviceTunnelName(s.ID))
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/tunnels: every app with a public tunnel.
func (a *App) handleServiceTunnels(w http.ResponseWriter, r *http.Request) {
	out := []serviceTunnel{}
	ids, _ := docker(r.Context(), "ps", "-a", "--filter", "label=ossr.tunnel", "--format", `{{.Label "ossr.tunnel"}}`)
	for _, f := range strings.Fields(ids) {
		id, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			continue
		}
		if s, err := a.service(id); err == nil {
			out = append(out, a.serviceTunnelStatus(r.Context(), s))
		}
	}
	writeJSON(w, out)
}

// GET /api/services/{id}/connect with "Upgrade: ossr-tcp": after the 101 the connection carries raw
// bytes to and from the service's private port. A full-access admin only: it is network access to
// the service, databases included.
func (a *App) handleConnect(w http.ResponseWriter, r *http.Request) {
	if a.readOnly(r) {
		httpError(w, http.StatusForbidden, "connecting needs a full-access token")
		return
	}
	s, ok := a.serviceFromPath(w, r)
	if !ok {
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "ossr-tcp") {
		httpError(w, http.StatusBadRequest, "open this from the desktop app")
		return
	}
	host, port := target(s)
	if port == 0 || host == "" {
		httpError(w, http.StatusBadRequest, "set the port "+s.Name+" listens on first")
		return
	}
	backend, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 5*time.Second)
	if err != nil {
		httpError(w, http.StatusBadGateway, s.Name+" is not accepting connections on port "+strconv.Itoa(port))
		return
	}
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		backend.Close()
		serverError(w, a, err)
		return
	}
	conn.SetDeadline(time.Time{}) // a database session can stay open for hours
	a.audit(r, a.actor(r), "CONNECT "+s.Name, s.Name, http.StatusSwitchingProtocols)
	buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: ossr-tcp\r\n\r\n")
	if buf.Flush() != nil {
		conn.Close()
		backend.Close()
		return
	}
	pipe(conn, buf.Reader, backend)
}

// pipe copies both ways until either side closes, then closes both.
func pipe(client net.Conn, clientReader io.Reader, backend net.Conn) {
	var once sync.Once
	closeBoth := func() { client.Close(); backend.Close() }
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); io.Copy(backend, clientReader); once.Do(closeBoth) }()
	go func() { defer wg.Done(); io.Copy(client, backend); once.Do(closeBoth) }()
	wg.Wait()
}
