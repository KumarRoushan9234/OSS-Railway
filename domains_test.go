package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOneAddressOneOwner(t *testing.T) {
	ts := newTestServer(t)
	a := ts.a
	a.cfg.PublicIP = "1.2.3.4"
	a.setSetting("base_domain", "example.com")
	a.setSetting("panel_domain", "panel.example.com")
	a.db.Exec(`INSERT INTO services(id, name, source, domain, created) VALUES
		(1, 'web', 'image', 'shop.example.com', 0), (2, 'api', 'image', '', 0)`)

	for domain, owner := range map[string]string{
		"panel.example.com": "the dashboard",
		"shop.example.com":  "web", // its custom domain
		"web.example.com":   "web", // its default address
		"api.example.com":   "",    // api's own, seen from api
		"free.example.com":  "",
	} {
		if got := a.hostUser(domain, 2); got != owner {
			t.Errorf("%s: owner %q, want %q", domain, got, owner)
		}
	}
	if why := a.nameClash("shop"); !strings.Contains(why, "web") {
		t.Errorf("a new app named shop would take web's address: %q", why)
	}
	if why := a.nameClash("panel"); !strings.Contains(why, "the dashboard") {
		t.Errorf("panel: %q", why)
	}
	if why := a.nameClash("blog"); why != "" {
		t.Errorf("blog: %q", why)
	}

	refused := func(method, path, body string) {
		t.Helper()
		if code, out := ts.call("session", method, path, body); code != 409 {
			t.Errorf("%s %s %s: %d %s", method, path, body, code, out)
		}
	}
	refused("PATCH", "/api/services/2", `{"domain":"shop.example.com"}`)
	refused("PATCH", "/api/services/2", `{"domain":"Panel.Example.com"}`)
	refused("POST", "/api/services", `{"name":"shop","source":"image","image":"nginx"}`)
	refused("PUT", "/api/settings", `{"panel_domain":"shop.example.com"}`)
	// A free domain, then its own default address, are saved. (The status isn't checked: saving
	// reloads Caddy, which these tests don't run.)
	for _, d := range []string{"api2.example.com", "api.example.com"} {
		ts.call("session", "PATCH", "/api/services/2", `{"domain":"`+d+`"}`)
		if s, _ := a.service(2); s.Domain != d {
			t.Errorf("%s was not saved: %q", d, s.Domain)
		}
	}
	if s, _ := a.service(2); len(a.serviceHosts(s)) != 1 {
		t.Errorf("hosts %v", a.serviceHosts(s))
	}
}

// Data saved before the checks existed must not break the whole proxy.
func TestCaddyfileListsAHostOnce(t *testing.T) {
	conf := caddyfile("", "panel.example.com", "ossr-panel:3000", []route{
		{hosts: []string{"panel.example.com", "a.example.com"}, upstream: "a:80"},
		{hosts: []string{"a.example.com"}, upstream: "b:80"},
	})
	for _, site := range []string{"panel.example.com", "a.example.com"} {
		if n := strings.Count(conf, site); n != 1 {
			t.Errorf("%s listed %d times:\n%s", site, n, conf)
		}
	}
	if strings.Contains(conf, "b:80") {
		t.Errorf("a route with no address of its own was written:\n%s", conf)
	}
}

func TestOnlyCaddyMayForwardAnAddress(t *testing.T) {
	a := &App{}
	a.caddyPeer.lookup = func(_ context.Context, host string) ([]string, error) {
		if host != caddyContainer {
			t.Errorf("looked up %q", host)
		}
		return []string{"172.18.0.2"}, nil
	}
	ip := func(remote, forwarded string) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}
		return a.clientIP(r)
	}
	for _, c := range []struct{ remote, forwarded, want string }{
		{"172.18.0.2:5000", "203.0.113.9", "203.0.113.9"},
		{"172.18.0.2:5000", "6.6.6.6, 203.0.113.9", "203.0.113.9"}, // only what Caddy added
		{"172.18.0.7:5000", "203.0.113.9", "172.18.0.7"},           // an app on the same network
		{"203.0.113.5:5000", "1.1.1.1", "203.0.113.5"},
		{"172.18.0.2:5000", "", "172.18.0.2"},
	} {
		if got := ip(c.remote, c.forwarded); got != c.want {
			t.Errorf("from %s forwarding %q: %s, want %s", c.remote, c.forwarded, got, c.want)
		}
	}
}
