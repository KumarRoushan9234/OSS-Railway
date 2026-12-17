package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A project is a group of services with a private network of their own: its apps reach its
// databases and each other, and nothing from another project can. Project 0 is the default one.
//
// Every project has two networks. Services run on the first. Caddy sits only on the second, which
// an app joins once it is healthy, so a new version gets no visitors before it is ready.

const projectSchema = `
CREATE TABLE IF NOT EXISTS projects (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  created INTEGER NOT NULL
);
`

var projectNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,18}[a-z0-9]$`)

// network is where a project's services run.
func (a *App) network(project int64) string {
	if project == 0 {
		return a.cfg.Network
	}
	return a.cfg.Network + "-p" + strconv.FormatInt(project, 10)
}

// routeNetwork is where Caddy reaches a project's healthy apps.
func (a *App) routeNetwork(project int64) string { return a.network(project) + "-route" }

// routeAlias is the name only healthy apps answer to. Service names have no dots, so it can't
// collide with one.
func routeAlias(s *Service) string {
	if alias := networkAlias(s); alias != "" {
		return alias + ".route"
	}
	return ""
}

func createNetwork(ctx context.Context, name string) error {
	if _, err := docker(ctx, "network", "inspect", name); err == nil {
		return nil
	}
	_, err := docker(ctx, "network", "create", "--label", "ossr.role=network", name)
	return err
}

// joinNetwork connects a container to a network; already being on it is fine.
func joinNetwork(ctx context.Context, network, container string, aliases ...string) error {
	args := []string{"network", "connect"}
	for _, alias := range aliases {
		if alias != "" {
			args = append(args, "--alias", alias)
		}
	}
	_, err := docker(ctx, append(args, network, container)...)
	if err != nil && strings.Contains(err.Error(), "already exists") {
		return nil
	}
	return err
}

// ensureNetworks creates a project's networks and puts the panel and Caddy where they belong.
// The panel and Caddy are only joined when they run as containers.
func (a *App) ensureNetworks(ctx context.Context, project int64) error {
	main, route := a.network(project), a.routeNetwork(project)
	for _, n := range []string{main, route} {
		if err := createNetwork(ctx, n); err != nil {
			return err
		}
	}
	if project != 0 && containerExists(ctx, panelContainer) {
		if err := joinNetwork(ctx, main, panelContainer); err != nil { // for health checks and connections
			return err
		}
	}
	if containerExists(ctx, caddyContainer) {
		return joinNetwork(ctx, route, caddyContainer)
	}
	return nil
}

func (a *App) ensureAllNetworks(ctx context.Context) error {
	ids := []int64{0}
	for _, p := range a.projects() {
		ids = append(ids, p.ID)
	}
	var errs []error
	for _, id := range ids {
		errs = append(errs, a.ensureNetworks(ctx, id))
	}
	return errors.Join(errs...)
}

// publish lets visitors reach a container that passed its health check.
func (a *App) publish(ctx context.Context, s *Service, container string) error {
	if err := joinNetwork(ctx, a.routeNetwork(s.ProjectID), container, routeAlias(s)); err != nil {
		return fmt.Errorf("could not put the new version on the routing network: %w", err)
	}
	return nil
}

type project struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"created"`
}

func (a *App) projects() []project {
	out := []project{}
	rows, err := a.db.Query(`SELECT id, name, created FROM projects ORDER BY name`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var p project
		if rows.Scan(&p.ID, &p.Name, &p.Created) == nil {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) projectExists(id int64) bool {
	return id == 0 || slices.ContainsFunc(a.projects(), func(p project) bool { return p.ID == id })
}

func (a *App) createProject(name string) (int64, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !projectNameRe.MatchString(name) || name == "default" {
		return 0, errors.New("project name: 2–20 lowercase letters, digits or dashes, starting with a letter")
	}
	res, err := a.db.Exec(`INSERT INTO projects(name, created) VALUES(?, ?)`, name, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, errors.New("a project with that name already exists")
		}
		return 0, err
	}
	return res.LastInsertId()
}

// GET /api/projects
func (a *App) handleProjects(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.projects()) }

// POST /api/projects {name}
func (a *App) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, err := a.createProject(in.Name)
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]int64{"id": id})
}

// DELETE /api/projects/{id}: only an empty one.
func (a *App) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok || !a.projectExists(id) {
		httpError(w, http.StatusNotFound, "project not found")
		return
	}
	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM services WHERE project_id = ?`, id).Scan(&n)
	if n > 0 {
		httpError(w, http.StatusConflict, "move or delete its services first")
		return
	}
	for network, member := range map[string]string{a.network(id): panelContainer, a.routeNetwork(id): caddyContainer} {
		docker(r.Context(), "network", "disconnect", "-f", network, member)
		docker(r.Context(), "network", "rm", network)
	}
	a.db.Exec(`DELETE FROM projects WHERE id = ?`, id)
	w.WriteHeader(http.StatusNoContent)
}

// movable explains why s can't move to another project: a ${{…}} reference would cross projects.
func (a *App) movable(s *Service, to int64) error {
	services, err := a.services()
	if err != nil {
		return err
	}
	byName := map[string]*Service{}
	for _, o := range services {
		byName[o.Name] = o
	}
	for _, o := range services {
		vars, err := a.env(o.ID)
		if err != nil {
			return err
		}
		for _, ref := range referencedServices(vars) {
			target := byName[ref]
			if o.ID == s.ID && target != nil && target.ID != s.ID && target.ProjectID != to {
				return fmt.Errorf("%s uses %s, which is in another project; remove that variable or move %s first", s.Name, ref, ref)
			}
			if o.ID != s.ID && ref == s.Name && o.ProjectID != to && o.ParentID != s.ID {
				return fmt.Errorf("%s uses %s; move or unlink %s first", o.Name, s.Name, o.Name)
			}
		}
	}
	return nil
}

// moveService moves a running service, and its pull request previews, to another project's networks.
func (a *App) moveService(ctx context.Context, s *Service, to int64) error {
	services, err := a.services()
	if err != nil {
		return err
	}
	for _, o := range services {
		if o.ID != s.ID && o.ParentID != s.ID {
			continue
		}
		from := o.ProjectID
		if o.Container != "" && containerExists(ctx, o.Container) {
			if err := a.ensureNetworks(ctx, to); err != nil {
				return err
			}
			alias := ""
			if !o.IsDatabase() {
				alias = networkAlias(o)
			}
			if err := joinNetwork(ctx, a.network(to), o.Container, alias); err != nil {
				return err
			}
			if !o.IsDatabase() {
				if err := joinNetwork(ctx, a.routeNetwork(to), o.Container, routeAlias(o)); err != nil {
					return err
				}
				docker(ctx, "network", "disconnect", a.routeNetwork(from), o.Container)
			}
			docker(ctx, "network", "disconnect", a.network(from), o.Container)
		}
		removeContainerQuiet(ctx, serviceTunnelName(o.ID)) // it was on the old network
		if _, err := a.db.Exec(`UPDATE services SET project_id = ? WHERE id = ?`, to, o.ID); err != nil {
			return err
		}
	}
	return nil
}

// copyName is a service's name in the copied environment, within the 32-character limit.
func copyName(name, env string) string {
	suffix := "-" + env
	if len(name)+len(suffix) > 32 {
		name = strings.TrimRight(name[:32-len(suffix)], "-")
	}
	return name + suffix
}

// POST /api/projects/{id}/copy {name}: a new project with a copy of every service, for staging.
// Settings and variables are copied and ${{…}} references point at the copies. Databases start
// empty with new passwords; custom domains are not copied.
func (a *App) handleCopyProject(w http.ResponseWriter, r *http.Request) {
	from, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || !a.projectExists(from) {
		httpError(w, http.StatusNotFound, "project not found")
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	created, id, err := a.copyProject(from, strings.ToLower(strings.TrimSpace(in.Name)))
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	go a.deployTemplate(created) // databases first, then the apps
	writeJSON(w, map[string]int64{"id": id, "services": int64(len(created))})
}

func (a *App) copyProject(from int64, env string) ([]*Service, int64, error) {
	all, err := a.services()
	if err != nil {
		return nil, 0, err
	}
	var src []*Service
	names := map[string]string{}
	for _, s := range all {
		if s.ProjectID == from && !s.IsExternal() && s.ParentID == 0 {
			src = append(src, s)
			names[s.Name] = copyName(s.Name, env)
		}
	}
	if len(src) == 0 {
		return nil, 0, errors.New("there is nothing to copy in this project")
	}
	seen := map[string]bool{}
	for _, s := range src {
		name := names[s.Name]
		if _, err := a.serviceByName(name); err == nil || seen[name] || !nameRe.MatchString(name) {
			return nil, 0, fmt.Errorf("the name %s is taken or too long; choose another environment name", name)
		}
		seen[name] = true
		if !s.IsDatabase() {
			if why := a.nameClash(name); why != "" {
				return nil, 0, fmt.Errorf("can't use the name %s: %s", name, why)
			}
		}
	}
	id, err := a.createProject(env)
	if err != nil {
		return nil, 0, err
	}
	var created []*Service
	for _, s := range src {
		res, err := a.db.Exec(`INSERT INTO services(name, source, repo, branch, image, root_dir, port, volume, cpu, memory, autodeploy, notify, check_path, predeploy, start_cmd, build_cmd, project_id, x, y, created)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			names[s.Name], s.Source, s.Repo, s.Branch, s.Image, s.RootDir, s.Port, s.Volume, s.CPU, s.Memory, s.AutoDeploy, s.Notify, s.CheckPath, s.Predeploy, s.StartCmd, s.BuildCmd, id, s.X, s.Y, now())
		if err != nil {
			return created, id, err
		}
		sid, _ := res.LastInsertId()
		c, err := a.service(sid)
		if err != nil {
			return created, id, err
		}
		vars, err := a.env(s.ID)
		if err != nil {
			return created, id, err
		}
		if t, ok := dbTemplates[s.Source]; ok {
			vars = t.vars(dbContainer(c), randomPassword())
		} else {
			for k, v := range vars {
				vars[k] = renameRefs(v, names)
			}
			if s.Source == "upload" {
				if err := a.copyUpload(s.ID, sid); err != nil {
					return created, id, err
				}
			}
		}
		if err := a.setEnv(sid, vars); err != nil {
			return created, id, err
		}
		created = append(created, c)
	}
	return created, id, nil
}

// renameRefs points ${{old.KEY}} references at the copied services.
func renameRefs(v string, names map[string]string) string {
	return refRe.ReplaceAllStringFunc(v, func(m string) string {
		p := refRe.FindStringSubmatch(m)
		if to, ok := names[p[1]]; ok {
			return "${{" + to + "." + p[2] + "}}"
		}
		return m
	})
}
