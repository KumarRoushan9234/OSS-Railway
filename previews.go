package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Pull request previews: when a GitHub service has previews on, each pull request from a branch
// of the same repository gets its own service, <name>-pr-<number>, with the parent's settings and
// its PREVIEW_ variables, redeployed on every push to the pull request and removed when it is closed.
// Pull requests from forks are never built: their code would run with this service's secrets.

const maxPreviews = 5 // per service, so a burst of pull requests cannot fill a small server

const previewPrefix = "PREVIEW_"

// previewEnv keeps a pull request's code, which nobody has reviewed yet, away from production
// secrets: a preview gets only the variables written for previews, without their prefix.
func previewEnv(parent map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range parent {
		if name, ok := strings.CutPrefix(k, previewPrefix); ok && name != "" {
			out[name] = v
		}
	}
	return out
}

type pullRequestEvent struct {
	Action      string `json:"action"`
	Number      int    `json:"number"`
	PullRequest struct {
		Title string `json:"title"`
		Head  struct {
			Ref  string `json:"ref"`
			Repo struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"head"`
		Base struct {
			Repo struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"base"`
	} `json:"pull_request"`
}

// previewName fits <parent>-pr-<n> into the 32-character name limit.
func previewName(parent string, pr int) string {
	suffix := "-pr-" + strconv.Itoa(pr)
	if len(parent)+len(suffix) > 32 {
		parent = strings.TrimRight(parent[:32-len(suffix)], "-")
	}
	return parent + suffix
}

func (a *App) previewOf(parentID int64, pr int) *Service {
	s, err := scanService(a.db.QueryRow(`SELECT `+serviceCols+` FROM services WHERE parent_id = ? AND pr = ?`, parentID, pr))
	if err != nil {
		return nil
	}
	return s
}

// handlePullRequest acts on one pull_request webhook and returns how many services it changed.
func (a *App) handlePullRequest(ev pullRequestEvent) int {
	repo := ev.PullRequest.Base.Repo.FullName
	fromFork := !strings.EqualFold(ev.PullRequest.Head.Repo.FullName, repo)
	services, _ := a.services()
	n := 0
	for _, parent := range services {
		if parent.Source != "github" || !parent.Previews || parent.ParentID != 0 || !strings.EqualFold(parent.Repo, repo) {
			continue
		}
		existing := a.previewOf(parent.ID, ev.Number)
		switch ev.Action {
		case "closed":
			if existing != nil {
				go a.deleteService(context.Background(), existing) // GitHub waits only 10 seconds for an answer
				n++
			}
		case "opened", "reopened", "synchronize":
			if fromFork {
				continue
			}
			s := existing
			if s == nil {
				var err error
				if s, err = a.createPreview(parent, ev.Number, ev.PullRequest.Head.Ref); err != nil {
					a.notify("deploy_failed", parent.ID, fmt.Sprintf("Preview of pull request #%d for %s was not created: %s", ev.Number, parent.Name, err))
					continue
				}
			}
			if _, err := a.deploy(s, fmt.Sprintf("PR #%d: %s", ev.Number, firstLine(ev.PullRequest.Title)), ""); err == nil {
				n++
			}
		}
	}
	return n
}

func (a *App) createPreview(parent *Service, pr int, branch string) (*Service, error) {
	if !branchRe.MatchString(branch) || strings.HasPrefix(branch, "-") {
		return nil, fmt.Errorf("unsupported branch name")
	}
	var count int
	a.db.QueryRow(`SELECT COUNT(*) FROM services WHERE parent_id = ?`, parent.ID).Scan(&count)
	if count >= maxPreviews {
		return nil, fmt.Errorf("it already has %d previews; close a pull request first", maxPreviews)
	}
	name := previewName(parent.Name, pr)
	if _, err := a.serviceByName(name); err == nil {
		return nil, fmt.Errorf("a service named %s already exists", name)
	}
	if why := a.nameClash(name); why != "" {
		return nil, fmt.Errorf("the name %s can't be used: %s", name, why)
	}
	// Previews deploy on pull request events only, so a push to the branch is not built twice.
	res, err := a.db.Exec(`INSERT INTO services(name, source, repo, branch, root_dir, port, volume, cpu, memory, check_path, start_cmd, build_cmd, project_id, autodeploy, parent_id, pr, x, y, created)
		VALUES(?, 'github', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
		name, parent.Repo, branch, parent.RootDir, parent.Port, parent.Volume, parent.CPU, parent.Memory, parent.CheckPath, parent.StartCmd, parent.BuildCmd, parent.ProjectID, parent.ID, pr,
		parent.X+float64(40*(count+1)), parent.Y+float64(140*(count+1)), now())
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	vars, err := a.env(parent.ID)
	if err == nil {
		err = a.setEnv(id, previewEnv(vars))
	}
	if err != nil {
		return nil, err
	}
	return a.service(id)
}

// deleteService removes a service's containers, volume and history, and its previews.
func (a *App) deleteService(ctx context.Context, s *Service) {
	if out, err := docker(ctx, "ps", "-aq", "--filter", "label=ossr.service="+strconv.FormatInt(s.ID, 10)); err == nil {
		for _, id := range strings.Fields(out) {
			name, _ := docker(ctx, "inspect", "-f", "{{.Name}}", id)
			a.removeContainer(ctx, strings.TrimPrefix(name, "/"))
		}
	}
	removeContainerQuiet(ctx, serviceTunnelName(s.ID))
	if s.IsDatabase() {
		docker(ctx, "volume", "rm", dbVolume(s))
	} else if s.Volume != "" {
		docker(ctx, "volume", "rm", appVolume(s))
	}
	// Its backups go with its data. Service ids are reused, so a backup left behind would show up
	// on the next new service and could be restored into it.
	a.pruneBackups(s.ID, 0)
	a.removeBuiltImages(ctx, s.ID, 0)
	os.Remove(a.uploadPath(s.ID)) // ids are reused
	for _, q := range []string{
		`DELETE FROM services WHERE id = ?`, `DELETE FROM env WHERE service_id = ?`,
		`DELETE FROM deployments WHERE service_id = ?`, `DELETE FROM metrics WHERE target = CAST(? AS TEXT)`,
		`DELETE FROM log_lines WHERE service_id = ?`,
		`DELETE FROM cron_runs WHERE job_id IN (SELECT id FROM cron_jobs WHERE service_id = ?)`, `DELETE FROM cron_jobs WHERE service_id = ?`, `DELETE FROM uptime_checks WHERE service_id = ?`,
	} {
		a.db.Exec(q, s.ID)
	}
	rows, err := a.db.Query(`SELECT `+serviceCols+` FROM services WHERE parent_id = ?`, s.ID)
	if err == nil {
		var children []*Service
		for rows.Next() {
			if c, err := scanService(rows); err == nil {
				children = append(children, c)
			}
		}
		rows.Close()
		for _, c := range children {
			a.deleteService(ctx, c)
		}
	}
	a.reloadProxy(ctx)
}
