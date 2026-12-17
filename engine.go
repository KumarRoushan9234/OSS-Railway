package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
)

// Containers that carry a service's variables are created through the Docker Engine API, never the
// docker CLI. The CLI, and the plugins and libraries it loads, read settings such as DOCKER_HOST,
// DOCKER_CONFIG and LD_PRELOAD from their own environment, so a variable passed there could send
// the panel's Docker commands to another host or make it run a program from a repository. Here the
// values travel only in the request body to the daemon's socket, and multi-line values work.

// containerSpec is what a service container needs: the subset of `docker run` the panel uses.
type containerSpec struct {
	Name       string
	Image      string
	Env        map[string]string
	Labels     map[string]string
	Entrypoint []string
	Cmd        []string
	Network    string
	Alias      string // other containers on Network reach it by this name; "" = none
	Restart    bool   // restart unless stopped
	LogDriver  string // "" = the daemon's default
	LogOpts    map[string]string
	Binds      []string // "volume:/path"
	CPU        float64  // cores; 0 = no limit
	MemoryMB   int      // 0 = no limit; swap is capped at the same value
	AutoRemove bool
}

var logRotation = map[string]string{"max-size": "10m", "max-file": "3"}

type engineCreate struct {
	Image            string            `json:"Image"`
	Env              []string          `json:"Env,omitempty"`
	Labels           map[string]string `json:"Labels,omitempty"`
	Entrypoint       []string          `json:"Entrypoint,omitempty"`
	Cmd              []string          `json:"Cmd,omitempty"`
	AttachStdout     bool              `json:"AttachStdout"`
	AttachStderr     bool              `json:"AttachStderr"`
	HostConfig       engineHostConfig  `json:"HostConfig"`
	NetworkingConfig *engineNetworking `json:"NetworkingConfig,omitempty"`
}

type engineHostConfig struct {
	NetworkMode   string `json:"NetworkMode,omitempty"`
	RestartPolicy struct {
		Name string `json:"Name,omitempty"`
	} `json:"RestartPolicy"`
	LogConfig struct {
		Type   string            `json:"Type,omitempty"`
		Config map[string]string `json:"Config,omitempty"`
	} `json:"LogConfig"`
	Binds      []string `json:"Binds,omitempty"`
	NanoCPUs   int64    `json:"NanoCpus,omitempty"`
	Memory     int64    `json:"Memory,omitempty"`
	MemorySwap int64    `json:"MemorySwap,omitempty"`
	AutoRemove bool     `json:"AutoRemove,omitempty"`
}

type engineNetworking struct {
	EndpointsConfig map[string]engineEndpoint `json:"EndpointsConfig"`
}

type engineEndpoint struct {
	Aliases []string `json:"Aliases,omitempty"`
}

// body is the JSON for POST /containers/create.
func (c containerSpec) body() engineCreate {
	b := engineCreate{Image: c.Image, Labels: c.Labels, Entrypoint: c.Entrypoint, Cmd: c.Cmd, AttachStdout: true, AttachStderr: true}
	for _, k := range sortedKeys(c.Env) {
		b.Env = append(b.Env, k+"="+c.Env[k])
	}
	h := &b.HostConfig
	h.NetworkMode = c.Network
	if c.Restart {
		h.RestartPolicy.Name = "unless-stopped"
	}
	h.LogConfig.Type, h.LogConfig.Config = c.LogDriver, c.LogOpts
	h.Binds = c.Binds
	if c.CPU > 0 {
		h.NanoCPUs = int64(math.Round(c.CPU * 1e9))
	}
	if c.MemoryMB > 0 {
		h.Memory = int64(c.MemoryMB) << 20
		h.MemorySwap = h.Memory
	}
	h.AutoRemove = c.AutoRemove
	if c.Network != "" && c.Alias != "" {
		b.NetworkingConfig = &engineNetworking{EndpointsConfig: map[string]engineEndpoint{c.Network: {Aliases: []string{c.Alias}}}}
	}
	return b
}

// engine is a client for the Docker Engine API.
type engine struct {
	client *http.Client
	base   string
}

// newEngine connects to host as given in DOCKER_HOST: unix:///path (the default socket when empty)
// or tcp://host:port without TLS.
func newEngine(host string) (*engine, error) {
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("DOCKER_HOST %q is not a valid address", host)
	}
	switch u.Scheme {
	case "unix":
		socket := u.Path
		dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}
		return &engine{client: &http.Client{Transport: &http.Transport{DialContext: dial}}, base: "http://docker"}, nil
	case "tcp":
		return &engine{client: &http.Client{}, base: "http://" + u.Host}, nil
	}
	return nil, fmt.Errorf("DOCKER_HOST %q is not supported: use unix:// or tcp://", host)
}

var errNoImage = errors.New("image not found")

func (e *engine) call(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.base+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach Docker: %w", err)
	}
	return resp, nil
}

// engineError reads the daemon's {"message": ...} reply.
func engineError(resp *http.Response) error {
	var e struct {
		Message string `json:"message"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
	if e.Message == "" {
		e.Message = resp.Status
	}
	return errors.New("docker: " + firstLine(e.Message))
}

// create makes the container and returns its id. errNoImage means the image must be pulled first.
func (e *engine) create(ctx context.Context, c containerSpec) (string, error) {
	resp, err := e.call(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(c.Name), c.body())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%w: %v", errNoImage, engineError(resp))
	}
	if resp.StatusCode != http.StatusCreated {
		return "", engineError(resp)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.ID == "" {
		return "", errors.New("docker: the container was created but its id could not be read")
	}
	return out.ID, nil
}

func (e *engine) start(ctx context.Context, id string) error {
	resp, err := e.call(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified {
		return engineError(resp)
	}
	return nil
}

var defaultEngine = sync.OnceValues(func() (*engine, error) { return newEngine(os.Getenv("DOCKER_HOST")) })

func (a *App) dockerEngine() (*engine, error) {
	if a.eng != nil {
		return a.eng, nil
	}
	return defaultEngine()
}

// createContainer creates a container, pulling its image first if the daemon doesn't have it
// (as `docker run` would). Pull output goes to logw.
func (a *App) createContainer(ctx context.Context, c containerSpec, logw io.Writer) (string, error) {
	e, err := a.dockerEngine()
	if err != nil {
		return "", err
	}
	id, err := e.create(ctx, c)
	if errors.Is(err, errNoImage) {
		if perr := a.pull(ctx, c.Image, logw); perr != nil {
			return "", fmt.Errorf("pull %s failed: %w", c.Image, perr)
		}
		id, err = e.create(ctx, c)
	}
	return id, err
}

// runDetached creates and starts a container, like `docker run -d`, and writes its short id to logw.
func (a *App) runDetached(ctx context.Context, c containerSpec, logw io.Writer) error {
	id, err := a.createContainer(ctx, c, logw)
	if err != nil {
		return err
	}
	e, _ := a.dockerEngine()
	if err := e.start(ctx, id); err != nil {
		a.removeContainer(context.WithoutCancel(ctx), c.Name)
		return err
	}
	if logw != nil {
		fmt.Fprintln(logw, id[:min(12, len(id))])
	}
	return nil
}

// jsonBody is v as a request body.
func jsonBody(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}
