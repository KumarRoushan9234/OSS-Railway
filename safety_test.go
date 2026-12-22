package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Only an admin may adopt a container, or change one that was adopted.
func TestOnlyAdminsTouchAdoptedContainers(t *testing.T) {
	ts := newTestServer(t)
	a := ts.a
	a.db.Exec(`INSERT INTO users(id, email, pass_hash, created, role) VALUES(2, 'm@b.c', 'x', 0, ?)`, roleMember)
	a.db.Exec(`INSERT INTO api_tokens(name, token_hash, scope, created, user_id) VALUES('m', ?, 'full', 0, 2)`, sha256Hex("ossr_member"))
	a.db.Exec(`INSERT INTO services(id, name, source, container, created) VALUES(1, 'legacy', ?, 'legacy', 0)`, externalSource)

	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/adopt", `{"containers":["other"]}`},
		{"POST", "/api/services/1/stop", ""},
		{"POST", "/api/services/1/start", ""},
		{"POST", "/api/services/1/restart", ""},
		{"PATCH", "/api/services/1", `{"memory":64}`},
		{"DELETE", "/api/services/1", ""},
	} {
		if code, out := ts.call("ossr_member", c.method, c.path, c.body); code != 403 {
			t.Errorf("member %s %s: %d %s", c.method, c.path, code, out)
		}
	}
	if code, out := ts.call("ossr_member", "GET", "/api/external", ""); code != 200 || strings.TrimSpace(out) != "[]" {
		t.Errorf("a member is offered nothing to adopt: %d %s", code, out)
	}
	if code, out := ts.call("ossr_member", "GET", "/api/services/1", ""); code != 200 {
		t.Errorf("a member can still look: %d %s", code, out)
	}
	if code, out := ts.call("ossr_full", "DELETE", "/api/services/1", ""); code >= 300 {
		t.Errorf("an admin can stop managing it: %d %s", code, out)
	}
}

func TestPreviewVariables(t *testing.T) {
	got := previewEnv(map[string]string{"DATABASE_URL": "production", "PREVIEW_DATABASE_URL": "test-only", "PREVIEW_": "x"})
	if len(got) != 1 || got["DATABASE_URL"] != "test-only" {
		t.Errorf("preview variables: %v", got)
	}
}

func TestOfficialImage(t *testing.T) {
	for image, want := range map[string]bool{
		officialImage + ":latest":     true,
		officialImage:                 true,
		officialImage + "-fork:1":     false,
		"ghcr.io/someone/oss-railway": false,
		"oss-railway:dev":             false,
	} {
		if isOfficialImage(image) != want {
			t.Errorf("%s: want %v", image, want)
		}
	}
}

// fakeDocker answers what an update asks, and notes whether the updater container was started.
const fakeDocker = `package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	line := strings.Join(os.Args[1:], " ")
	switch {
	case strings.Contains(line, ".Mounts"):
		fmt.Println("ossr-data")
	case strings.Contains(line, ".Config.Image"):
		fmt.Println("ghcr.io/kumarroushan9234/oss-railway:latest")
	case strings.Contains(line, ".RepoDigests"):
		fmt.Println("ghcr.io/kumarroushan9234/oss-railway@sha256:abc")
	case strings.Contains(line, "{{.Image}}"):
		fmt.Println("sha256:old")
	case strings.Contains(line, "{{.Id}}"):
		fmt.Println("sha256:new")
	case strings.Contains(line, " verify "):
		if os.Getenv("FAKE_SIGNED") != "1" || !strings.HasSuffix(line, "@sha256:abc") {
			os.Exit(1)
		}
	case strings.Contains(line, "ossr-panel-updater") && os.Args[1] == "run":
		os.WriteFile(os.Getenv("FAKE_MARKER"), []byte(line), 0o600)
	}
}
`

func TestUpdateRefusesAnUnsignedImage(t *testing.T) {
	tmp := t.TempDir()
	name := "docker"
	if filepath.Ext(os.Args[0]) == ".exe" {
		name += ".exe"
	}
	buildHelper(t, filepath.Join(tmp, "src"), fakeDocker, filepath.Join(tmp, name))
	t.Setenv("PATH", tmp+string(os.PathListSeparator)+os.Getenv("PATH"))
	if path, _ := exec.LookPath("docker"); filepath.Dir(path) != tmp {
		t.Fatalf("the fake docker is not first: %s", path)
	}
	marker := filepath.Join(tmp, "updater")
	t.Setenv("FAKE_MARKER", marker)
	a := newTestServer(t).a

	if err := a.startPanelUpdate(context.Background()); !errors.Is(err, errUnsigned) {
		t.Fatalf("unsigned image: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("an unsigned image was installed")
	}

	t.Setenv("FAKE_SIGNED", "1")
	if err := a.startPanelUpdate(context.Background()); err != nil {
		t.Fatalf("signed image: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("a signed image was not installed")
	}
}
