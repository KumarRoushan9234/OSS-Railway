package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"time"
)

type dbTemplate struct {
	image string
	port  int
	data  string // data directory inside the container
	cmd   []string
	vars  func(host, pw string) map[string]string
}

var dbTemplates = map[string]dbTemplate{
	"postgres": {
		image: "postgres:17-alpine", port: 5432, data: "/var/lib/postgresql/data",
		vars: func(h, pw string) map[string]string {
			return map[string]string{
				"POSTGRES_USER": "postgres", "POSTGRES_PASSWORD": pw, "POSTGRES_DB": "app",
				"PGHOST": h, "PGPORT": "5432", "PGUSER": "postgres", "PGPASSWORD": pw, "PGDATABASE": "app",
				"DATABASE_URL": fmt.Sprintf("postgresql://postgres:%s@%s:5432/app", pw, h),
			}
		},
	},
	"mysql": {
		image: "mysql:8.4", port: 3306, data: "/var/lib/mysql",
		vars: func(h, pw string) map[string]string {
			return map[string]string{
				"MYSQL_ROOT_PASSWORD": pw, "MYSQL_DATABASE": "app",
				"MYSQLHOST": h, "MYSQLPORT": "3306", "MYSQLUSER": "root", "MYSQLPASSWORD": pw, "MYSQLDATABASE": "app",
				"DATABASE_URL": fmt.Sprintf("mysql://root:%s@%s:3306/app", pw, h),
			}
		},
	},
	"redis": {
		image: "redis:7-alpine", port: 6379, data: "/data",
		cmd: []string{"sh", "-c", `exec redis-server --appendonly yes --requirepass "$REDIS_PASSWORD"`},
		vars: func(h, pw string) map[string]string {
			return map[string]string{
				"REDIS_PASSWORD": pw, "REDISHOST": h, "REDISPORT": "6379",
				"REDIS_URL": fmt.Sprintf("redis://default:%s@%s:6379", pw, h),
			}
		},
	},
	"mongo": {
		image: "mongo:8", port: 27017, data: "/data/db",
		vars: func(h, pw string) map[string]string {
			return map[string]string{
				"MONGO_INITDB_ROOT_USERNAME": "mongo", "MONGO_INITDB_ROOT_PASSWORD": pw,
				"MONGO_URL": fmt.Sprintf("mongodb://mongo:%s@%s:27017", pw, h),
			}
		},
	},
}

func dbContainer(s *Service) string { return "ossr-" + s.Name }
func dbVolume(s *Service) string    { return "ossr-" + s.Name + "-data" }

// databaseContainer keeps its data in its own volume and is reached by its container name.
func (a *App) databaseContainer(s *Service, vars map[string]string) containerSpec {
	t := dbTemplates[s.Source]
	return containerSpec{
		Name: dbContainer(s), Image: t.image, Cmd: t.cmd, Env: vars, Network: a.network(s.ProjectID), Restart: true,
		Labels:  map[string]string{"ossr.service": strconv.FormatInt(s.ID, 10)},
		LogOpts: logRotation, Binds: []string{dbVolume(s) + ":" + t.data}, CPU: s.CPU, MemoryMB: s.Memory,
	}
}

// startDatabase runs the database container, or starts it again if it exists.
func (a *App) startDatabase(ctx context.Context, s *Service, logw io.Writer) error {
	t := dbTemplates[s.Source]
	name := dbContainer(s)
	switch {
	case containerRunning(ctx, name):
		fmt.Fprintf(logw, "==> %s is already running\n", name)
	case containerExists(ctx, name):
		fmt.Fprintf(logw, "==> Starting %s\n", name)
		if _, err := docker(ctx, "start", name); err != nil {
			return err
		}
	default:
		vars, err := a.env(s.ID)
		if err != nil {
			return err
		}
		if err := a.ensureNetworks(ctx, s.ProjectID); err != nil {
			return err
		}
		fmt.Fprintf(logw, "==> Pulling %s\n", t.image)
		if err := a.pull(ctx, t.image, logw); err != nil {
			return fmt.Errorf("pull failed: %w", err)
		}
		fmt.Fprintf(logw, "==> Starting %s\n", name)
		if err := a.runDetached(ctx, a.databaseContainer(s, vars), logw); err != nil {
			return fmt.Errorf("database did not start: %w", err)
		}
	}
	fmt.Fprintf(logw, "==> Waiting for %s to accept connections\n", name)
	if err := waitHealthy(ctx, name, t.port, 120*time.Second); err != nil {
		return err
	}
	a.db.Exec(`UPDATE services SET container = ?, port = ? WHERE id = ?`, name, t.port, s.ID)
	fmt.Fprintf(logw, "==> Ready. Reference it from apps with ${{%s.%s}}\n", s.Name, firstURLKey(s.Source))
	return nil
}

func firstURLKey(source string) string {
	switch source {
	case "redis":
		return "REDIS_URL"
	case "mongo":
		return "MONGO_URL"
	}
	return "DATABASE_URL"
}

type limitedBuffer struct {
	buf []byte
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - len(b.buf); room > 0 {
		if len(p) > room {
			b.buf = append(b.buf, p[:room]...)
		} else {
			b.buf = append(b.buf, p...)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return string(b.buf) }
