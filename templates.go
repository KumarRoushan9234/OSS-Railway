package main

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// One-click templates: popular self-hosted apps with their database, volume and variables wired.
// Values may use {{secret}} (a new random value), {{url}} and {{host}} (the app's public address),
// and {{db.KEY}}, which becomes a ${{<name>-db.KEY}} reference to the template's database.

type tplService struct {
	Suffix string            `json:"suffix"` // "" for the app, "db" for its database
	Source string            `json:"source"`
	Image  string            `json:"image,omitempty"`
	Port   int               `json:"port,omitempty"`
	Volume string            `json:"volume,omitempty"`
	Env    map[string]string `json:"-"`
}

type appTemplate struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Services    []tplService `json:"services"`
}

var appTemplates = []appTemplate{
	{ID: "n8n", Name: "n8n", Description: "Workflow automation", Services: []tplService{
		{Suffix: "db", Source: "postgres"},
		{Source: "image", Image: "n8nio/n8n:latest", Port: 5678, Volume: "/home/node/.n8n", Env: map[string]string{
			"N8N_ENCRYPTION_KEY": "{{secret}}", "WEBHOOK_URL": "{{url}}/", "N8N_EDITOR_BASE_URL": "{{url}}", "N8N_PROTOCOL": "https", "N8N_PROXY_HOPS": "1",
			"DB_TYPE": "postgresdb", "DB_POSTGRESDB_HOST": "{{db.PGHOST}}", "DB_POSTGRESDB_PORT": "5432", "DB_POSTGRESDB_DATABASE": "{{db.PGDATABASE}}",
			"DB_POSTGRESDB_USER": "{{db.PGUSER}}", "DB_POSTGRESDB_PASSWORD": "{{db.PGPASSWORD}}", "GENERIC_TIMEZONE": "UTC", "N8N_RUNNERS_ENABLED": "true",
		}},
	}},
	{ID: "uptime-kuma", Name: "Uptime Kuma", Description: "Uptime monitoring and status pages", Services: []tplService{
		{Source: "image", Image: "louislam/uptime-kuma:1", Port: 3001, Volume: "/app/data"},
	}},
	{ID: "umami", Name: "Umami", Description: "Privacy-friendly web analytics", Services: []tplService{
		{Suffix: "db", Source: "postgres"},
		{Source: "image", Image: "ghcr.io/umami-software/umami:postgresql-latest", Port: 3000, Env: map[string]string{
			"DATABASE_URL": "{{db.DATABASE_URL}}", "APP_SECRET": "{{secret}}",
		}},
	}},
	{ID: "ghost", Name: "Ghost", Description: "Blog and newsletter", Services: []tplService{
		{Suffix: "db", Source: "mysql"},
		{Source: "image", Image: "ghost:5-alpine", Port: 2368, Volume: "/var/lib/ghost/content", Env: map[string]string{
			"url": "{{url}}", "database__client": "mysql", "database__connection__host": "{{db.MYSQLHOST}}", "database__connection__user": "root",
			"database__connection__password": "{{db.MYSQLPASSWORD}}", "database__connection__database": "app",
		}},
	}},
	{ID: "vaultwarden", Name: "Vaultwarden", Description: "Password manager for Bitwarden apps", Services: []tplService{
		{Source: "image", Image: "vaultwarden/server:latest", Port: 80, Volume: "/data", Env: map[string]string{"DOMAIN": "{{url}}"}},
	}},
	{ID: "gitea", Name: "Gitea", Description: "Git hosting with issues and pull requests", Services: []tplService{
		{Suffix: "db", Source: "postgres"},
		{Source: "image", Image: "gitea/gitea:1", Port: 3000, Volume: "/data", Env: map[string]string{
			"GITEA__database__DB_TYPE": "postgres", "GITEA__database__HOST": "{{db.PGHOST}}:5432", "GITEA__database__NAME": "{{db.PGDATABASE}}",
			"GITEA__database__USER": "{{db.PGUSER}}", "GITEA__database__PASSWD": "{{db.PGPASSWORD}}", "GITEA__server__ROOT_URL": "{{url}}/", "GITEA__server__DOMAIN": "{{host}}",
		}},
	}},
}

func findTemplate(id string) (appTemplate, bool) {
	for _, t := range appTemplates {
		if t.ID == id {
			return t, true
		}
	}
	return appTemplate{}, false
}

func tplName(prefix, suffix string) string {
	if suffix == "" {
		return prefix
	}
	return prefix + "-" + suffix
}

var tplVarRe = regexp.MustCompile(`\{\{(secret|url|host|db\.[A-Z_]+)\}\}`)

// expandTemplateValue fills in a template variable's placeholders for the app named prefix.
func expandTemplateValue(v, prefix, host string) string {
	return tplVarRe.ReplaceAllStringFunc(v, func(m string) string {
		key := m[2 : len(m)-2]
		switch {
		case key == "secret":
			return randomPassword()
		case key == "url":
			return siteURL(host)
		case key == "host":
			return host
		}
		return "${{" + tplName(prefix, "db") + "." + strings.TrimPrefix(key, "db.") + "}}"
	})
}

// GET /api/templates
func (a *App) handleTemplates(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, appTemplates)
}

// POST /api/templates/{id} {name}: creates the template's services and deploys them, database first.
func (a *App) handleCreateFromTemplate(w http.ResponseWriter, r *http.Request) {
	t, ok := findTemplate(r.PathValue("id"))
	if !ok {
		httpError(w, http.StatusNotFound, "no such template")
		return
	}
	var in struct {
		Name      string `json:"name"`
		ProjectID int64  `json:"project_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	prefix := strings.ToLower(strings.TrimSpace(in.Name))
	if prefix == "" {
		prefix = t.ID
	}
	if !a.projectExists(in.ProjectID) {
		httpError(w, http.StatusBadRequest, "no such project")
		return
	}
	created, err := a.createFromTemplate(t, prefix, in.ProjectID)
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	views := []any{}
	for _, s := range created {
		views = append(views, a.view(r.Context(), s))
	}
	writeJSON(w, views)
}

func (a *App) createFromTemplate(t appTemplate, prefix string, project int64) ([]*Service, error) {
	inputs := make([]serviceInput, len(t.Services))
	for i, ts := range t.Services {
		inputs[i] = serviceInput{Name: tplName(prefix, ts.Suffix), Source: ts.Source, Image: ts.Image, Port: ts.Port, Volume: ts.Volume}
		if err := inputs[i].validate(); err != nil {
			return nil, err
		}
		if _, err := a.serviceByName(inputs[i].Name); err == nil {
			return nil, errors.New("a service named " + inputs[i].Name + " already exists; choose another name")
		}
		if _, isDB := dbTemplates[inputs[i].Source]; !isDB {
			if why := a.nameClash(inputs[i].Name); why != "" {
				return nil, errors.New("can't use the name " + inputs[i].Name + ": " + why)
			}
		}
	}
	var created []*Service
	for i, ts := range t.Services {
		in := inputs[i]
		res, err := a.db.Exec(`INSERT INTO services(name, source, image, port, volume, project_id, created) VALUES(?,?,?,?,?,?,?)`, in.Name, in.Source, in.Image, in.Port, in.Volume, project, now())
		if err != nil {
			return created, err
		}
		id, _ := res.LastInsertId()
		s, _ := a.service(id)
		vars := map[string]string{}
		if dt, ok := dbTemplates[s.Source]; ok {
			vars = dt.vars(dbContainer(s), randomPassword())
		} else {
			host := a.serviceHosts(s)[0]
			for k, v := range ts.Env {
				vars[k] = expandTemplateValue(v, prefix, host)
			}
		}
		if err := a.setEnv(s.ID, vars); err != nil {
			return created, err
		}
		created = append(created, s)
	}
	go a.deployTemplate(created)
	return created, nil
}

// deployTemplate starts the databases and waits until they accept connections, then deploys the apps,
// so an app never boots before its database is there.
func (a *App) deployTemplate(services []*Service) {
	for _, s := range services {
		if s.IsDatabase() {
			id, err := a.deploy(s, "template", "")
			if err == nil {
				a.waitDeployment(id, 5*time.Minute)
			}
		}
	}
	for _, s := range services {
		if !s.IsDatabase() {
			a.deploy(s, "template", "")
		}
	}
}

func (a *App) waitDeployment(id int64, timeout time.Duration) string {
	var status string
	poll(context.Background(), timeout, func() bool {
		a.db.QueryRow(`SELECT status FROM deployments WHERE id = ?`, id).Scan(&status)
		return status == "live" || status == "failed"
	})
	return status
}
