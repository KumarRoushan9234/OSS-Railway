package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const caddyContainer = "ossr-caddy"
const caddyImage = "caddy:2-alpine"

var (
	proxyMu sync.Mutex
	// appliedProxyConf is the Caddyfile Caddy last loaded. Caddy resets connections that are
	// mid-handshake on every reload, so an unchanged config is not reloaded.
	appliedProxyConf string
)

var hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9-]{2,63}$`)

func validHost(h string) bool { return len(h) <= 253 && hostRe.MatchString(h) }

// ensureProxy starts the Caddy container on ports 80/443 and loads the current routes.
func (a *App) ensureProxy(ctx context.Context) error {
	if err := a.ensureNetwork(ctx); err != nil {
		return err
	}
	if !containerExists(ctx, caddyContainer) {
		_, err := docker(ctx, "run", "-d", "--name", caddyContainer, "--restart", "unless-stopped",
			"--network", a.cfg.Network,
			"-p", "80:80", "-p", "443:443", "-p", "443:443/udp",
			"-v", "ossr-caddy-data:/data", "-v", "ossr-caddy-config:/config",
			"--label", "ossr.role=proxy",
			caddyImage)
		if err != nil {
			return err
		}
		proxyMu.Lock()
		appliedProxyConf = ""
		proxyMu.Unlock()
	}
	if err := a.ensureAllNetworks(ctx); err != nil {
		return err
	}
	return a.reloadProxy(ctx)
}

func dashedIP(ip string) string { return strings.ReplaceAll(ip, ".", "-") }

// panelHost is the HTTPS hostname of the dashboard ("" = only plain http on the IP).
func (a *App) panelHost() string { return a.panelHostFor(a.setting("panel_domain")) }

func (a *App) panelHostFor(domain string) string {
	if domain != "" {
		return domain
	}
	if a.cfg.PublicIP != "" {
		return dashedIP(a.cfg.PublicIP) + ".sslip.io"
	}
	return ""
}

// serviceHosts are the hostnames routed to an app: its custom domain plus a default one.
func (a *App) serviceHosts(s *Service) []string { return a.hostsFor(s, a.setting("base_domain")) }

func (a *App) hostsFor(s *Service, base string) []string {
	var hosts []string
	if s.Domain != "" {
		hosts = append(hosts, s.Domain)
	}
	var own string
	switch {
	case base != "":
		own = s.Name + "." + base
	case a.cfg.PublicIP != "":
		own = s.Name + "." + dashedIP(a.cfg.PublicIP) + ".sslip.io"
	default:
		own = s.Name + ".localhost"
	}
	if own != s.Domain {
		hosts = append(hosts, own)
	}
	return hosts
}

func siteURL(host string) string {
	if strings.HasSuffix(host, ".localhost") {
		return "http://" + host
	}
	return "https://" + host
}

func siteAddr(host string) string {
	if strings.HasSuffix(host, ".localhost") {
		return "http://" + host
	}
	return host
}

type route struct {
	hosts    []string
	upstream string
}

// caddyfile renders the full proxy config. Every host was validated on input,
// and is validated again here so a bad row can never inject Caddy directives.
// A host is listed once: the dashboard keeps its own, then the first route that has it.
func caddyfile(email, panelHost, panelUpstream string, routes []route) string {
	var b strings.Builder
	if email != "" && !strings.ContainsAny(email, " \n{}") {
		fmt.Fprintf(&b, "{\n\temail %s\n}\n\n", email)
	}
	// Plain-http catch-all so a fresh server answers on http://<ip> before any domain exists.
	fmt.Fprintf(&b, ":80 {\n\treverse_proxy %s\n}\n\n", panelUpstream)
	listed := map[string]bool{}
	if panelHost != "" && validHost(panelHost) {
		listed[panelHost] = true
		fmt.Fprintf(&b, "%s {\n\treverse_proxy %s\n}\n\n", panelHost, panelUpstream)
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].upstream < routes[j].upstream })
	for _, r := range routes {
		var addrs []string
		for _, h := range r.hosts {
			if validHost(h) && !listed[h] {
				listed[h] = true
				addrs = append(addrs, siteAddr(h))
			}
		}
		if len(addrs) == 0 {
			continue
		}
		// lb_try_duration retries a refused connection while an app restarts instead of failing the request.
		fmt.Fprintf(&b, "%s {\n\treverse_proxy %s {\n\t\tlb_try_duration 5s\n\t}\n}\n\n", strings.Join(addrs, ", "), r.upstream)
	}
	return b.String()
}

func (a *App) reloadProxy(ctx context.Context) error {
	proxyMu.Lock()
	defer proxyMu.Unlock()
	services, err := a.services()
	if err != nil {
		return err
	}
	var apps []*Service
	var containers []string
	for _, s := range services {
		if s.IsDatabase() || s.IsExternal() || s.Container == "" || s.Port == 0 {
			continue
		}
		apps = append(apps, s)
		containers = append(containers, s.Container)
	}
	aliases := containerAliases(ctx, containers)
	var routes []route
	for _, s := range apps {
		routes = append(routes, route{hosts: a.serviceHosts(s), upstream: routeUpstream(s, aliases[s.Container])})
	}
	conf := caddyfile(a.setting("acme_email"), a.panelHost(), a.cfg.Upstream, routes)
	if conf == appliedProxyConf {
		return nil
	}
	path := filepath.Join(a.cfg.DataDir, "Caddyfile")
	if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
		return err
	}
	if _, err := docker(ctx, "cp", path, caddyContainer+":/etc/caddy/Caddyfile"); err != nil {
		return err
	}
	if _, err := docker(ctx, "exec", caddyContainer, "caddy", "reload", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"); err != nil {
		return err
	}
	appliedProxyConf = conf
	return nil
}

// routeUpstream is where Caddy sends an app's traffic: its network alias, which every deploy's
// container carries, so a redeploy leaves the Caddyfile unchanged and needs no reload. A container
// started before aliases existed keeps its own name until its next deploy.
func routeUpstream(s *Service, aliases []string) string {
	host := s.Container
	switch alias := networkAlias(s); {
	case alias == "":
	case slices.Contains(aliases, routeAlias(s)):
		host = routeAlias(s)
	case slices.Contains(aliases, alias):
		host = alias
	}
	return fmt.Sprintf("%s:%d", host, s.Port)
}

// containerAliases maps each running container to its network aliases, in one docker call.
func containerAliases(ctx context.Context, containers []string) map[string][]string {
	out := map[string][]string{}
	if len(containers) == 0 {
		return out
	}
	args := append([]string{"inspect", "-f", "{{.Name}} {{range .NetworkSettings.Networks}}{{join .Aliases \" \"}} {{end}}"}, containers...)
	text, _ := dockerStdout(ctx, args...) // a missing container fails the call but the others still print
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			out[strings.TrimPrefix(fields[0], "/")] = fields[1:]
		}
	}
	return out
}

// proxyPeer remembers Caddy's address on the Docker network.
type proxyPeer struct {
	mu     sync.Mutex
	ips    []net.IP
	at     time.Time
	lookup func(ctx context.Context, host string) ([]string, error) // tests replace it
}

const proxyPeerTTL = 10 * time.Second // Caddy gets a new address when its container is recreated

// is reports whether ip is Caddy's.
func (p *proxyPeer) is(ip net.IP) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ip == nil {
		return false
	}
	if time.Since(p.at) > proxyPeerTTL {
		lookup := p.lookup
		if lookup == nil {
			lookup = net.DefaultResolver.LookupHost
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		found, _ := lookup(ctx, caddyContainer)
		p.ips, p.at = nil, time.Now()
		for _, f := range found {
			p.ips = append(p.ips, net.ParseIP(f))
		}
	}
	return slices.ContainsFunc(p.ips, ip.Equal)
}
