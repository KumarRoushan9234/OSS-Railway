package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Apps are reached by their network alias, which follows redeploys; databases by their container.
func TestTarget(t *testing.T) {
	for _, c := range []struct {
		s    Service
		host string
		port int
	}{
		{Service{Name: "web", Source: "github", Port: 3000, Container: "ossr-web-7"}, "web", 3000},
		{Service{Name: "db", Source: "postgres", Container: "ossr-db"}, "ossr-db", 5432},
		{Service{Name: "cache", Source: "redis", Container: "ossr-cache"}, "ossr-cache", 6379},
		{Service{Name: "old", Source: externalSource, Port: 8080, Container: "old-container"}, "old-container", 8080},
	} {
		if h, p := target(&c.s); h != c.host || p != c.port {
			t.Errorf("%s: got %s:%d, want %s:%d", c.s.Name, h, p, c.host, c.port)
		}
	}
}

// connect opens an upgraded connection to a service as the desktop app does.
func connect(t *testing.T, ts *testServer, token string, id int64) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(ts.url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	req, _ := http.NewRequest("GET", ts.url+"/api/services/"+strconv.FormatInt(id, 10)+"/connect", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "ossr-tcp")
	req.Write(conn)
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, req)
	if err != nil {
		t.Fatal(err)
	}
	return conn, br, res.StatusCode
}

// A full-access token gets a raw connection to the service's private port; a read-only one does not.
func TestConnectCarriesBytesToTheService(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	port := echo.Addr().(*net.TCPAddr).Port

	ts := newTestServer(t)
	res, _ := ts.a.db.Exec(`INSERT INTO services(name, source, port, container, created) VALUES('old', ?, ?, '127.0.0.1', 0)`, externalSource, port)
	id, _ := res.LastInsertId()

	if _, _, code := connect(t, ts, "ossr_read", id); code != http.StatusForbidden {
		t.Fatalf("read-only token: got %d", code)
	}
	conn, br, code := connect(t, ts, "ossr_full", id)
	defer conn.Close()
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("full token: got %d", code)
	}
	conn.Write([]byte("PING\n"))
	line, err := br.ReadString('\n')
	if err != nil || line != "PING\n" {
		t.Fatalf("echo: %q %v", line, err)
	}
	var actions int
	ts.a.db.QueryRow(`SELECT COUNT(*) FROM audit WHERE action = 'CONNECT old'`).Scan(&actions)
	if actions != 1 {
		t.Errorf("connections are audited: %d rows", actions)
	}
}

// A plain GET (a browser following a link) is refused, and so is a service with nothing listening.
func TestConnectRefusals(t *testing.T) {
	ts := newTestServer(t)
	res, _ := ts.a.db.Exec(`INSERT INTO services(name, source, port, container, created) VALUES('old', ?, 1, '127.0.0.1', 0)`, externalSource)
	id, _ := res.LastInsertId()
	if code, _ := ts.call("ossr_full", "GET", "/api/services/"+strconv.FormatInt(id, 10)+"/connect", ""); code != http.StatusBadRequest {
		t.Errorf("no upgrade: got %d", code)
	}
	_, _, code := connect(t, ts, "ossr_full", id)
	if code != http.StatusBadGateway {
		t.Errorf("nothing listening: got %d", code)
	}
}

// A database never gets a public tunnel.
func TestNoPublicTunnelForDatabases(t *testing.T) {
	ts := newTestServer(t)
	res, _ := ts.a.db.Exec(`INSERT INTO services(name, source, container, created) VALUES('db', 'postgres', 'ossr-db', 0)`)
	id, _ := res.LastInsertId()
	code, body := ts.call("ossr_full", "POST", "/api/services/"+strconv.FormatInt(id, 10)+"/tunnel", "")
	if code != http.StatusBadRequest || !strings.Contains(body, "desktop app") {
		t.Errorf("got %d %s", code, body)
	}
}
