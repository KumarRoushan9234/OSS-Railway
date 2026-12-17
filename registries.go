package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Logins for private image registries. Passwords are encrypted at rest and reach Docker only
// through a config file that exists for the length of one command.

const registrySchema = `
CREATE TABLE IF NOT EXISTS registries (
  host TEXT PRIMARY KEY,
  username TEXT NOT NULL,
  password TEXT NOT NULL
);
`

const dockerHub = "docker.io"

var registryHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,200}[a-z0-9])?(:[0-9]{1,5})?$`)

// registryArgs returns the docker CLI flags that sign it in to the saved registries, and a
// function that removes the login file. With no registries there are no flags.
func (a *App) registryArgs() ([]string, func(), error) {
	none := func() {}
	if a.db == nil {
		return nil, none, nil
	}
	rows, err := a.db.Query(`SELECT host, username, password FROM registries`)
	if err != nil {
		return nil, none, err
	}
	defer rows.Close()
	auths := map[string]map[string]string{}
	for rows.Next() {
		var host, user, enc string
		if err := rows.Scan(&host, &user, &enc); err != nil {
			return nil, none, err
		}
		pass, err := a.decrypt(enc)
		if err != nil {
			return nil, none, err
		}
		if host == dockerHub {
			host = "https://index.docker.io/v1/"
		}
		auths[host] = map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))}
	}
	if len(auths) == 0 {
		return nil, none, rows.Err()
	}
	dir, err := os.MkdirTemp(a.cfg.DataDir, ".docker-login-")
	if err != nil {
		return nil, none, err
	}
	done := func() { os.RemoveAll(dir) }
	b, _ := json.Marshal(map[string]any{"auths": auths})
	if err := os.WriteFile(filepath.Join(dir, "config.json"), b, 0o600); err != nil {
		done()
		return nil, none, err
	}
	return []string{"--config", dir}, done, nil
}

// pull downloads an image, signed in to any saved registry.
func (a *App) pull(ctx context.Context, image string, logw io.Writer) error {
	args, done, err := a.registryArgs()
	if err != nil {
		return err
	}
	defer done()
	return dockerTo(ctx, logw, nil, append(args, "pull", image)...)
}

type registryView struct {
	Host     string `json:"host"`
	Username string `json:"username"`
}

// GET /api/registries: never the passwords.
func (a *App) handleRegistries(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(`SELECT host, username FROM registries ORDER BY host`)
	if err != nil {
		serverError(w, a, err)
		return
	}
	defer rows.Close()
	out := []registryView{}
	for rows.Next() {
		var v registryView
		if rows.Scan(&v.Host, &v.Username) == nil {
			out = append(out, v)
		}
	}
	writeJSON(w, out)
}

// POST /api/registries {host, username, password}: adds or replaces a login.
func (a *App) handleSaveRegistry(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Host     string `json:"host"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Host = strings.ToLower(strings.TrimSpace(in.Host))
	if in.Host == "" {
		in.Host = dockerHub
	}
	in.Username = strings.TrimSpace(in.Username)
	if !registryHostRe.MatchString(in.Host) {
		httpError(w, http.StatusBadRequest, "registry is a host like ghcr.io, without https://")
		return
	}
	if in.Username == "" || strings.Contains(in.Username, ":") || len(in.Username) > 200 || in.Password == "" || len(in.Password) > 4000 {
		httpError(w, http.StatusBadRequest, "enter a username and a password or access token")
		return
	}
	enc, err := a.encrypt(in.Password)
	if err != nil {
		serverError(w, a, err)
		return
	}
	if _, err := a.db.Exec(`INSERT INTO registries(host, username, password) VALUES(?, ?, ?)
		ON CONFLICT(host) DO UPDATE SET username = excluded.username, password = excluded.password`, in.Host, in.Username, enc); err != nil {
		serverError(w, a, err)
		return
	}
	a.handleRegistries(w, r)
}

// DELETE /api/registries/{host}
func (a *App) handleDeleteRegistry(w http.ResponseWriter, r *http.Request) {
	a.db.Exec(`DELETE FROM registries WHERE host = ?`, r.PathValue("host"))
	w.WriteHeader(http.StatusNoContent)
}
