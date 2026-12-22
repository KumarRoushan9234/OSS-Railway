# OSS Railway

Self-hosted Railway-like PaaS. One Go binary (API + embedded dashboard) that drives Docker and Caddy on the server.

## Stack
- Go (package `main`, flat files at the root), SQLite via `modernc.org/sqlite` (no cgo)
- Dashboard: React 19 + TypeScript + Vite in `web/`, built to `web/dist` and embedded in the binary
- Talks to Docker by running the `docker` CLI. Builds use Railpack (`railpack prepare`) + `docker buildx`
- Caddy runs as a container (`ossr-caddy`); the panel writes the Caddyfile and reloads it

## Commands
- Build UI: `cd web && npm ci && npm run build`
- All checks: `sh scripts/check.sh` (gofmt, vet, tests, UI build, installer syntax)
- Run locally: build the image and run it as a container on the `ossr` network (see README). `go run .` alone cannot reach app containers for health checks.
- Panel image: `docker build -t oss-railway .`
- Dashboard dev server: `cd web && npm run dev` (http://localhost:5176, API proxied to the panel on http://localhost)
- Desktop app: build the dashboard first (it is bundled), then `cd desktop && cargo test && cargo run` (Tauri 2; UI is plain HTML/JS in `desktop/ui`, the dashboard proxy in `src/proxy.rs`)
- Lockfile: regenerate `web/package-lock.json` in a Linux container (`node:24-alpine`), or `npm ci` fails in the Docker build

## Conventions
- Containers, networks and volumes the panel owns are prefixed `ossr-` and labelled `ossr.service=<id>`
- Never put secrets in logs. Env values are encrypted with the key in `<data>/secret.key`
- Shell out with `exec.Command(name, args...)` only — never a shell string
- Service variables never go into a CLI's environment (it reads DOCKER_HOST, DOCKER_CONFIG, LD_PRELOAD…): containers that carry them are created through the Engine API (`engine.go`), and builds get them as `--secret src=` files
- Audit: every non-GET `/api` request is logged by middleware; never log request bodies
- Security routes (tokens, 2FA, passkeys, password) use `authSession` and team, the dashboard tunnel and GitHub App setup use `adminSession` (browser only); `auth` and `admin` also accept API tokens (the desktop app runs the dashboard on a token). App tunnels and local connections (`apptunnels.go`) are `admin`; the desktop proxy adds `/__ossr/browser` and `/__ossr/ports`
- Docs: `docs/ROADMAP.md`, `docs/TEST-CHECKLIST.md`, `docs/COMPARISON.md`; website in `site/`
