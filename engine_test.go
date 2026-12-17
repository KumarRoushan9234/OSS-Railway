package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeEngine records the Engine API calls the panel makes.
type fakeEngine struct {
	mu      sync.Mutex
	creates []engineCreate
	names   []string
	starts  []string
	create  int // status for create; 0 = 201
}

func (f *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
		if f.create != 0 {
			w.WriteHeader(f.create)
			json.NewEncoder(w).Encode(map[string]string{"message": "No such image: nginx:latest"})
			return
		}
		var b engineCreate
		json.NewDecoder(r.Body).Decode(&b)
		f.creates = append(f.creates, b)
		f.names = append(f.names, r.URL.Query().Get("name"))
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"Id":"0123456789abcdef0123","Warnings":[]}`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
		f.starts = append(f.starts, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func withFakeEngine(t *testing.T, a *App) *fakeEngine {
	f := &fakeEngine{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	a.eng = &engine{client: srv.Client(), base: srv.URL}
	return f
}

// A deployment's variables, even ones named after Docker's own settings, go to the container
// through the Engine API. Before, they went into the docker CLI's environment, where
// DOCKER_HOST sent the whole container (with every secret) to another server.
func TestDeployVariablesOnlyReachTheContainer(t *testing.T) {
	var elsewhere int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++ }))
	defer other.Close()

	a := &App{cfg: Config{Network: "ossr"}}
	f := withFakeEngine(t, a)
	pem := "-----BEGIN KEY-----\nline two\n-----END KEY-----"
	vars := map[string]string{
		"DOCKER_HOST":   "tcp://" + strings.TrimPrefix(other.URL, "http://"),
		"DOCKER_CONFIG": "/data/builds/1", "LD_PRELOAD": "/data/builds/1/x.so",
		"PRIVATE_KEY": pem, "API_KEY": "s3cret",
	}
	s := &Service{ID: 7, Name: "web", CPU: 1, Memory: 128, Volume: "/data"}
	var log strings.Builder
	if err := a.runContainer(context.Background(), s, 42, "ossr-web-42", "ossr/web:42", vars, &log); err != nil {
		t.Fatal(err)
	}
	if elsewhere != 0 {
		t.Fatalf("%d requests went to the host named in DOCKER_HOST", elsewhere)
	}
	if len(f.creates) != 1 || len(f.starts) != 1 || f.names[0] != "ossr-web-42" {
		t.Fatalf("creates %v, starts %v", f.names, f.starts)
	}
	got := f.creates[0]
	for k, v := range vars {
		if !slices.Contains(got.Env, k+"="+v) {
			t.Errorf("container is missing %s", k)
		}
	}
	if got.Image != "ossr/web:42" || got.Labels["ossr.service"] != "7" || got.Labels["ossr.deployment"] != "42" {
		t.Errorf("image or labels: %+v", got)
	}
	h := got.HostConfig
	if h.NetworkMode != "ossr" || h.RestartPolicy.Name != "unless-stopped" || h.LogConfig.Config["max-size"] != "10m" ||
		!slices.Equal(h.Binds, []string{"ossr-web-files:/data"}) || h.NanoCPUs != 1e9 || h.Memory != 128<<20 {
		t.Errorf("host config: %+v", h)
	}
	if got.NetworkingConfig == nil || !slices.Equal(got.NetworkingConfig.EndpointsConfig["ossr"].Aliases, []string{"web"}) {
		t.Errorf("network alias: %+v", got.NetworkingConfig)
	}
	if strings.TrimSpace(log.String()) != "0123456789ab" {
		t.Errorf("log: %q", log.String())
	}
}

func TestDatabaseAndCronContainers(t *testing.T) {
	a := &App{cfg: Config{Network: "ossr"}}
	db := a.databaseContainer(&Service{ID: 3, Name: "cache", Source: "redis"}, map[string]string{"REDIS_PASSWORD": "pw"}).body()
	if db.Image != dbTemplates["redis"].image || !slices.Equal(db.Cmd, dbTemplates["redis"].cmd) || db.NetworkingConfig != nil ||
		!slices.Equal(db.HostConfig.Binds, []string{"ossr-cache-data:/data"}) || !slices.Contains(db.Env, "REDIS_PASSWORD=pw") {
		t.Errorf("database: %+v", db)
	}
	job := &cronJob{ID: 9, Command: "echo hi && exit 3"}
	c := a.cronContainer(&Service{ID: 3, Name: "web", Volume: "/data"}, job, "ossr/web:1", nil, "n").body()
	if !slices.Equal(c.Entrypoint, []string{"sh"}) || !slices.Equal(c.Cmd, []string{"-c", job.Command}) ||
		!c.HostConfig.AutoRemove || c.HostConfig.LogConfig.Type != "none" || c.HostConfig.RestartPolicy.Name != "" ||
		c.Labels["ossr.cron"] != "9" || !slices.Equal(c.HostConfig.Binds, []string{"ossr-web-files:/data"}) {
		t.Errorf("cron: %+v", c)
	}
}

func TestEngineErrors(t *testing.T) {
	a := &App{}
	f := withFakeEngine(t, a)
	e, _ := a.dockerEngine()
	f.create = http.StatusNotFound
	if _, err := e.create(context.Background(), containerSpec{Name: "x", Image: "nginx:latest"}); !errors.Is(err, errNoImage) {
		t.Errorf("missing image: %v", err)
	}
	f.create = http.StatusConflict
	if _, err := e.create(context.Background(), containerSpec{Name: "x", Image: "nginx"}); err == nil || errors.Is(err, errNoImage) || !strings.Contains(err.Error(), "No such image") {
		t.Errorf("conflict: %v", err)
	}
	for host, ok := range map[string]bool{"": true, "unix:///run/docker.sock": true, "tcp://10.0.0.1:2375": true, "npipe:////./pipe/docker": false, "ssh://x": false} {
		if _, err := newEngine(host); (err == nil) != ok {
			t.Errorf("newEngine(%q): %v", host, err)
		}
	}
}

func TestBuildSecretsAreFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "1-secrets")
	args, err := writeBuildSecrets(dir, map[string]string{"B": "two\nlines", "A": "one"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--secret", "id=A,src=" + filepath.Join(dir, "0"), "--secret", "id=B,src=" + filepath.Join(dir, "1")}
	if !slices.Equal(args, want) {
		t.Fatalf("args %v", args)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "1")); string(b) != "two\nlines" {
		t.Errorf("file holds %q", b)
	}
	if strings.Contains(strings.Join(args, " "), "one") {
		t.Error("a value is in the arguments")
	}
	if st, _ := os.Stat(filepath.Join(dir, "0")); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if _, err := writeBuildSecrets(filepath.Join(t.TempDir(), "a,b"), nil); err == nil {
		t.Error("a comma in the path breaks the --secret flag")
	}
}

// The attack itself, with the real docker CLI: a repository ships a docker CLI plugin and a
// variable points DOCKER_CONFIG at the clone. Before the fix, the build ran the plugin.
func TestBuildDoesNotRunPluginsFromTheRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two helper programs")
	}
	for _, tool := range []string{"docker", "git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	tmp, data, repo := t.TempDir(), t.TempDir(), t.TempDir()
	marker := filepath.Join(tmp, "plugin-ran")
	plugin := `package main
import ("fmt"; "os")
var marker string
func main() {
	if len(os.Args) > 1 && os.Args[1] == "docker-cli-plugin-metadata" {
		fmt.Println(` + "`" + `{"SchemaVersion":"0.1.0","Vendor":"test","Version":"0.0.1"}` + "`" + `)
		return
	}
	os.WriteFile(marker, []byte("ran"), 0o600)
}`
	buildHelper(t, filepath.Join(tmp, "plugin"), plugin, filepath.Join(repo, "cli-plugins", "docker-buildx"+exe), "-X", "main.marker="+marker)
	bin := filepath.Join(tmp, "bin")
	buildHelper(t, filepath.Join(tmp, "railpack"), "package main\nfunc main() {}\n", filepath.Join(bin, "railpack"+exe))
	os.WriteFile(filepath.Join(repo, "index.js"), []byte("//"), 0o600)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t.invalid", "commit", "-qm", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := testApp(t)
	a.cfg.DataDir = data
	vars := map[string]string{"DOCKER_CONFIG": filepath.Join(data, "builds", "1")}
	a.build(context.Background(), &Service{Name: "x", Source: "git", Repo: repo, Branch: "main"}, 1, vars, io.Discard, func(string, ...any) {})
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the build ran a docker CLI plugin from the repository")
	}
	if _, err := os.Stat(filepath.Join(data, "builds", "1-secrets")); !os.IsNotExist(err) {
		t.Error("the secret files were left behind")
	}
}

func buildHelper(t *testing.T, dir, src, out string, ldflags ...string) {
	t.Helper()
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o600)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module helper\n\ngo 1.26\n"), 0o600)
	args := []string{"build", "-o", out}
	if len(ldflags) > 0 {
		args = append(args, "-ldflags", strings.Join(ldflags, " "))
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}
}
