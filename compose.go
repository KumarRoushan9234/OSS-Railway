package main

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Docker Compose import: each service with an image becomes an image service with its variables,
// port and one persistent folder. Apps reach each other by their Compose names, as in Compose,
// because every app container also answers to its service name on the panel's network.
// Services built from source are skipped: they need a repository.

const maxComposeSize = 256 << 10

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Image       string    `yaml:"image"`
	Build       yaml.Node `yaml:"build"`
	Environment yaml.Node `yaml:"environment"`
	EnvFile     yaml.Node `yaml:"env_file"`
	Ports       []any     `yaml:"ports"`
	Expose      []any     `yaml:"expose"`
	Volumes     []any     `yaml:"volumes"`
	DependsOn   yaml.Node `yaml:"depends_on"`
	Command     yaml.Node `yaml:"command"`
	Entrypoint  yaml.Node `yaml:"entrypoint"`
}

// composePlan is what an import will create; the dashboard shows it before anything is created.
type composePlan struct {
	Services []plannedService `json:"services"`
	Skipped  []skipped        `json:"skipped"`
}

type plannedService struct {
	Name     string            `json:"name"`
	Image    string            `json:"image"`
	Port     int               `json:"port"`
	Volume   string            `json:"volume"`
	Env      map[string]string `json:"-"`
	EnvNames []string          `json:"env"`
	After    []string          `json:"after"`
	Notes    []string          `json:"notes"`
}

type skipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

var shellVarRe = regexp.MustCompile(`\$\{?[A-Za-z_][A-Za-z0-9_]*`)

// planCompose reads a docker-compose.yml. It only reads; nothing is created.
func planCompose(src string, taken func(string) string) (composePlan, error) {
	plan := composePlan{Services: []plannedService{}, Skipped: []skipped{}}
	if len(src) > maxComposeSize {
		return plan, errors.New("the file is larger than 256 KB")
	}
	var f composeFile
	if err := yaml.Unmarshal([]byte(src), &f); err != nil {
		return plan, errors.New("not valid YAML: " + firstLine(err.Error()))
	}
	if len(f.Services) == 0 {
		return plan, errors.New("no services: the file needs a services: section")
	}
	if len(f.Services) > 50 {
		return plan, errors.New("more than 50 services")
	}
	names := make([]string, 0, len(f.Services))
	for n := range f.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, raw := range names {
		cs := f.Services[raw]
		name := strings.ReplaceAll(strings.ToLower(raw), "_", "-")
		switch {
		case !nameRe.MatchString(name):
			plan.Skipped = append(plan.Skipped, skipped{raw, "the name must be 2–32 lowercase letters, digits or dashes"})
			continue
		case cs.Image == "" && !cs.Build.IsZero():
			plan.Skipped = append(plan.Skipped, skipped{raw, "built from source: create it from GitHub or a Git URL instead"})
			continue
		case cs.Image == "":
			plan.Skipped = append(plan.Skipped, skipped{raw, "no image"})
			continue
		case !imageRe.MatchString(cs.Image):
			plan.Skipped = append(plan.Skipped, skipped{raw, "the image name has unsupported characters (variables like ${TAG} are not filled in)"})
			continue
		}
		if why := taken(name); why != "" {
			plan.Skipped = append(plan.Skipped, skipped{raw, why})
			continue
		}
		ps := plannedService{Name: name, Image: cs.Image, Env: map[string]string{}, After: dependsOn(cs.DependsOn), Notes: []string{}}
		ps.Port = composePort(cs.Ports, cs.Expose)
		ps.Volume, ps.Notes = composeVolume(cs.Volumes, ps.Notes)
		ps.Notes = composeEnv(cs.Environment, ps.Env, ps.Notes)
		if !cs.EnvFile.IsZero() {
			ps.Notes = append(ps.Notes, "env_file is not read: add those variables in Variables")
		}
		if !cs.Command.IsZero() || !cs.Entrypoint.IsZero() {
			ps.Notes = append(ps.Notes, "command and entrypoint are not used: the image's own start command runs")
		}
		ps.EnvNames = sortedKeys(ps.Env)
		plan.Services = append(plan.Services, ps)
	}
	// Dependencies that were skipped or are not in the file are dropped, so the order still works.
	planned := map[string]bool{}
	for _, s := range plan.Services {
		planned[s.Name] = true
	}
	for i, s := range plan.Services {
		var after []string
		for _, d := range s.After {
			if d = strings.ReplaceAll(strings.ToLower(d), "_", "-"); planned[d] {
				after = append(after, d)
			}
		}
		plan.Services[i].After = after
	}
	return plan, nil
}

// dependsOn reads both the list form and the map form of depends_on.
func dependsOn(n yaml.Node) []string {
	var out []string
	switch n.Kind {
	case yaml.SequenceNode:
		n.Decode(&out)
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			out = append(out, n.Content[i].Value)
		}
	}
	return out
}

// composePort is the container port: the right side of the first "host:container" mapping, or the first exposed one.
func composePort(ports, expose []any) int {
	for _, p := range append(ports, expose...) {
		var target string
		switch v := p.(type) {
		case string:
			target = v
		case int:
			target = strconv.Itoa(v)
		case map[string]any: // long syntax: {target: 80, published: 8080}
			target = fmt.Sprint(v["target"])
		}
		target = strings.SplitN(target, "/", 2)[0] // "80/tcp"
		if i := strings.LastIndex(target, ":"); i >= 0 {
			target = target[i+1:]
		}
		if n, err := strconv.Atoi(target); err == nil && n > 0 && n < 65536 {
			return n
		}
	}
	return 0
}

// composeVolume keeps the first folder as the app's persistent folder.
func composeVolume(vols []any, notes []string) (string, []string) {
	var paths []string
	for _, v := range vols {
		var source, target string
		switch x := v.(type) {
		case string:
			parts := strings.Split(x, ":")
			switch len(parts) {
			case 1:
				target = parts[0]
			default:
				source, target = parts[0], parts[1]
			}
		case map[string]any:
			source, _ = x["source"].(string)
			target, _ = x["target"].(string)
		}
		if target == "" {
			continue
		}
		if strings.HasPrefix(source, ".") || strings.HasPrefix(source, "/") || strings.HasPrefix(source, "~") {
			notes = append(notes, "host folder "+source+" is not copied: "+target+" starts empty")
		}
		paths = append(paths, target)
	}
	if len(paths) == 0 {
		return "", notes
	}
	if validVolumePath(paths[0]) != nil {
		return "", append(notes, "volume "+paths[0]+" is not allowed and was left out")
	}
	if len(paths) > 1 {
		notes = append(notes, "only "+paths[0]+" is kept; "+strings.Join(paths[1:], ", ")+" will not survive a redeploy")
	}
	return paths[0], notes
}

// composeEnv reads the map and the list ("KEY=value") forms of environment.
func composeEnv(n yaml.Node, env map[string]string, notes []string) []string {
	add := func(k, v string, hasValue bool) {
		switch {
		case !envKeyRe.MatchString(k):
			notes = append(notes, "variable "+k+" has an invalid name and was left out")
		case !hasValue:
			notes = append(notes, k+" has no value in the file: set it in Variables")
		default:
			if shellVarRe.MatchString(v) && !refRe.MatchString(v) {
				notes = append(notes, k+" uses a ${…} variable that Compose would fill in: check it in Variables")
			}
			env[k] = v
		}
	}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			v := n.Content[i+1]
			add(n.Content[i].Value, v.Value, v.Tag != "!!null")
		}
	case yaml.SequenceNode:
		for _, item := range n.Content {
			k, v, ok := strings.Cut(item.Value, "=")
			add(k, v, ok)
		}
	}
	return notes
}

// orderServices puts every service after the ones it depends on (a cycle keeps file order).
func orderServices(services []plannedService) []plannedService {
	done := map[string]bool{}
	var out []plannedService
	for len(out) < len(services) {
		progress := false
		for _, s := range services {
			if done[s.Name] {
				continue
			}
			ready := true
			for _, d := range s.After {
				ready = ready && done[d]
			}
			if ready {
				done[s.Name], progress = true, true
				out = append(out, s)
			}
		}
		if !progress { // a cycle: add the rest as they are
			for _, s := range services {
				if !done[s.Name] {
					done[s.Name] = true
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// POST /api/compose {yaml, create}: without create it returns the plan; with it, creates and deploys.
func (a *App) handleCompose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		YAML      string `json:"yaml"`
		Create    bool   `json:"create"`
		ProjectID int64  `json:"project_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	plan, err := planCompose(in.YAML, func(name string) string {
		if _, err := a.serviceByName(name); err == nil {
			return "a service named " + name + " already exists"
		}
		return a.nameClash(name)
	})
	if err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !in.Create {
		writeJSON(w, plan)
		return
	}
	if len(plan.Services) == 0 {
		httpError(w, http.StatusBadRequest, "nothing to create")
		return
	}
	if !a.projectExists(in.ProjectID) {
		httpError(w, http.StatusBadRequest, "no such project")
		return
	}
	var created []*Service
	for i, ps := range orderServices(plan.Services) {
		res, err := a.db.Exec(`INSERT INTO services(name, source, image, port, volume, x, y, project_id, created) VALUES(?, 'image', ?, ?, ?, ?, ?, ?, ?)`,
			ps.Name, ps.Image, ps.Port, ps.Volume, float64(i%4)*280, float64(i/4)*180, in.ProjectID, now())
		if err != nil {
			serverError(w, a, err)
			return
		}
		id, _ := res.LastInsertId()
		if err := a.setEnv(id, ps.Env); err != nil {
			serverError(w, a, err)
			return
		}
		s, _ := a.service(id)
		created = append(created, s)
	}
	go a.deployInOrder(created)
	views := []any{}
	for _, s := range created {
		views = append(views, a.view(r.Context(), s))
	}
	writeJSON(w, map[string]any{"services": views, "skipped": plan.Skipped})
}

// deployInOrder deploys one service at a time, each after the one before has started (or failed).
func (a *App) deployInOrder(services []*Service) {
	for _, s := range services {
		if id, err := a.deploy(s, "compose import", ""); err == nil {
			a.waitDeployment(id, 10*time.Minute)
		}
	}
}
