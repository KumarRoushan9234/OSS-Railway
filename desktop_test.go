package main

import (
	"strings"
	"testing"
)

// The desktop app shows the full dashboard with an API token. An admin's full token runs the
// server; nothing a stolen token could use to keep or widen access is reachable with one.
func TestTokensInTheDashboard(t *testing.T) {
	ts := newTestServer(t) // user 1 is the admin; ossr_full and ossr_read are theirs
	ts.a.db.Exec(`INSERT INTO users(id, email, pass_hash, role, created) VALUES(2, 'm@b.c', 'x', 'member', 0)`)
	ts.a.db.Exec(`INSERT INTO api_tokens(name, token_hash, scope, created, user_id) VALUES('mf', ?, 'full', 0, 2)`, sha256Hex("ossr_memberfull"))

	if code, out := ts.call("ossr_full", "GET", "/api/me", ""); code != 200 || !strings.Contains(out, `"role":"admin"`) || !strings.Contains(out, `"token":"full"`) {
		t.Errorf("me with a full token: %d %s", code, out)
	}
	if _, out := ts.call("ossr_read", "GET", "/api/me", ""); !strings.Contains(out, `"token":"read"`) {
		t.Errorf("me with a read token: %s", out)
	}
	if _, out := ts.call("session", "GET", "/api/me", ""); !strings.Contains(out, `"token":""`) {
		t.Errorf("me in a browser: %s", out)
	}
	if _, out := ts.call("ossr_nope", "GET", "/api/me", ""); !strings.Contains(out, `"user":null`) {
		t.Errorf("me with a wrong token: %s", out)
	}

	for _, c := range []struct {
		as, method, path, body string
		want                   int
	}{
		{"ossr_full", "GET", "/api/settings", "", 200},
		{"ossr_full", "GET", "/api/audit", "", 200},
		{"ossr_read", "GET", "/api/settings", "", 200},
		{"ossr_memberfull", "GET", "/api/settings", "", 403},
		{"ossr_memberfull", "PUT", "/api/settings", `{"base_domain":"x.io"}`, 403},
		// Browser only: these create accounts, open the server to the internet, or grant access.
		{"ossr_full", "GET", "/api/team", "", 401},
		{"ossr_full", "POST", "/api/team/invites", `{"role":"admin"}`, 401},
		{"ossr_full", "POST", "/api/tunnel", "", 401},
		{"ossr_full", "GET", "/api/github/manifest", "", 401},
		{"ossr_full", "POST", "/api/tokens", `{"name":"x","scope":"full"}`, 401},
		{"ossr_full", "POST", "/api/password", `{}`, 401},
		{"ossr_full", "POST", "/api/2fa/disable", `{}`, 401},
		{"session", "GET", "/api/team", "", 200},
	} {
		if code, out := ts.call(c.as, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s %s: %d, want %d (%s)", c.as, c.method, c.path, code, c.want, out)
		}
	}
}
