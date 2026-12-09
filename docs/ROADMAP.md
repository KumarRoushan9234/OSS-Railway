# Roadmap

Status as of 2026-12-07. "Local" means tested on Docker Desktop on Windows. "VM" means tested on one real Azure Ubuntu 24.04 VM (4 cores, 16 GB) that was already running other services.

## Built

| Area | What exists | Tested |
|---|---|---|
| Install | `install.sh` (Docker, swap, firewall, panel + Caddy), `npx oss-railway setup root@IP` | **VM**: the real `curl \| sh` command; re-running it to update (5 s, data kept); the documented uninstall (nothing of the server's own left touched); a fresh install with `npx oss-railway setup azureuser@IP -i key.pem` from Windows (9 s). The same 42-check test passed after each install |
| Panel | One Go binary, SQLite, embedded React dashboard; ~50 MB RAM panel + ~48 MB Caddy | local |
| Deploys | Dockerfile, no Dockerfile (Railpack), Docker image; health-checked switch; rollback (3 images) | local |
| GitHub | GitHub App via manifest, repo import (private repos), push-to-deploy webhook (HMAC checked) | **end to end**: app created on a real account, private repo deployed, `git push` redeployed through a tunnel |
| Domains / HTTPS | Caddy auto HTTPS, custom domains, `name.<ip>.sslip.io` | **VM**: real Let's Encrypt certificates for the panel and for app subdomains, issued automatically |
| Databases | Postgres, MySQL, Redis, MongoDB; `${{db.KEY}}` references, drag to link | Postgres, Redis |
| Env vars | Encrypted at rest, raw editor | local |
| Logs | Live build and runtime logs; stored 7 days in SQLite FTS5, searchable per service or across all | local |
| Metrics | Host + per-container CPU, memory, network, disk; 7 days | local |
| Adopt existing containers | Shows every container not created by the panel on the canvas (grouped by Compose project); adopt one or a whole project for logs, metrics, crash alerts, restart/stop/start and live limits; never rebuilt, recreated or re-routed; "stop managing" hands it back | local: 25 checks incl. a real crash and stop-managing; your `runner-stream` containers were listed but not touched |
| Server view | Every listening port (container), every container incl. external, volumes, disk | **VM**: shows the VM's own services as external; process names blank under AppArmor |
| Resources | CPU/memory limits applied live; usage + suggested limits; allocation split across services with overcommit warnings | **VM**: 0.5 CPU / 256 MB applied to a running container |
| Alerts | Crash, crash loop, OOM, deploy/backup/cron failed, down/up, disk, memory; email, Telegram, Slack, Discord and any webhook; per service: all, failures only, or off | email through a local SMTP server; Telegram/Slack/Discord payloads against fake servers in tests, not yet real ones |
| Uptime / status page | Per-app check path, every minute through Caddy and HTTPS; down after 2 failures, up on recovery; 24 h / 7 d / 30 d and 30 daily bars; optional public `/status` page (names only) | tests with a fake app; dashboard and status page checked locally at 375–1920 px |
| Backups / reports | Daily backups of Postgres, MySQL, Redis, MongoDB and app volumes (keep 7), restore from the dashboard (backs up first), S3/R2 off-site copies, daily report email | **VM**: backup and restore of all four databases and a volume, copy to an S3-compatible server |
| Panel upkeep | Newest-release check, one-click update that rolls back if the new version does not start, daily panel backup (database + key, keep 7) | release check against the real GitHub API and panel backup locally; the update itself not yet run on a server |
| Compose import | Paste a `docker-compose.yml`: image services with ports, variables, first volume, dependencies (deployed in order) and network aliases; build-only services, bind mounts and `${VAR}` images are listed as skipped or noted | tests and the dashboard locally; not yet deployed on a server |
| Team accounts | Admin, member, viewer; one-time invite links (7 days); viewers read-only in the dashboard and their tokens forced read-only; settings, server upkeep and audit admin-only; at least one admin kept | tests and the dashboard locally (admin and viewer) |
| PR previews | Per GitHub service: `<name>-pr-<n>` built from the pull request's branch with the service's variables, rebuilt on push, deleted on close; forks skipped; at most 5 per service | tests with signed fake webhooks; not yet with a real pull request. Existing GitHub Apps need the Pull request event and read access turned on |
| Volumes, cron, templates | Persistent app folders; cron jobs in the app's image with history and failure alerts; one-click n8n, Uptime Kuma, Umami, Ghost, Vaultwarden, Gitea | **VM**: cron runs and failure alerts; templates by tests |
| Sign-in security | bcrypt password, rate limits, CSRF header, TOTP 2FA, 10 recovery codes, emailed one-time link, passkeys, change password, sign out other browsers, audit log | local; passkeys by a software-authenticator test, not yet with a real device |
| API / AI agents | API tokens (read/full, expiry), MCP endpoint `/api/mcp` with 35 tools (read, system info, deploy, restart, stop/start, rollback, variables, limits, adopt, backups and restore, volumes, cron, templates, uptime, alert rules, Compose import, previews, panel version; no delete) and a stdio bridge `npx oss-railway mcp` for Claude Desktop | curl and tests; not yet from a real Claude client |
| AI analysis | Any OpenAI-compatible endpoint explains failed deploys and logs (Ollama by default) | local Ollama `qwen2.5:7b` |
| Remote access | Cloudflare quick tunnel, or your own tunnel token, for the dashboard; a quick tunnel per app (`ossr-tunnel-<id>`, to the app's network alias, so it follows redeploys; never for databases); local connections from the desktop app (`GET /api/services/<id>/connect` with `Upgrade: ossr-tcp`, full-access admin only, audited) | dashboard tunnel end to end; local connections end to end through the real desktop proxy and a local panel (echo service); app tunnels by tests, not yet on a server |
| Settings pages | Settings is a page with a section per page: General, Account, Security, Domains, GitHub, Team, Remote access, Off-site backups, AI, Alerts (channels and history by day, filter by kind and service), Daily report (today's report, send now), Status page (each app's 24 h / 7 d / 30 d uptime and bars), Activity (search, filters, day groups, details) | local at 375–1920 px, light and dark |
| Desktop app | Tauri app: many servers, tokens in the OS keychain, status, logs, deploy/restart, analysis with local Ollama, opens each dashboard in the same window with a back arrow, opens links and browser-only pages (sign-in security, team, GitHub connection) in the system browser, local ports to services, system info, System/Light/Dark theme; the full dashboard signed in with the server's token through a private local proxy (sign-in security, team and remote access stay in the browser); tray icon with notifications for new alerts, one running copy, self-update from GitHub releases (signed) | Windows: proxy tests (cookie gate, Host check, token never in the page, streamed logs), a live run against a local panel (Compose import, settings, panel backup through the token), and the real app driven by UI Automation (Open dashboard → signed-in dashboard with services); close-to-tray and single instance. Linux builds in CI. Against the VM (0.5.2): dashboard in the same window, stats popup, Resources, back and reopen, driven by UI Automation. Notifications on screen and a real update not yet seen. No macOS build |
| Dashboard | Canvas with drag and link, side panels, Ctrl+K, System/Light/Dark themes, accent colours, Instrument Sans + JetBrains Mono (bundled Google Fonts), 375–1920 px | local |
| CI / releases | Checks on every push; every push to main releases binaries, image, desktop installers, npm | not run yet (first push pending) |
| Website | `site/` on GitHub Pages: features and docs | local preview |

## Still to do

1. **More real-server runs**: done once on Azure Ubuntu 24.04 (install, HTTPS, update, image deploy, Railpack build, crash restart, MCP, 2FA). Still to do: Debian/RHEL, ARM, a 1 GB server, a custom domain, and surviving a host reboot.
2. **Real notifications**: send to a real Telegram bot, Slack and Discord webhook; a real SMTP provider (Resend, SES).
3. **Passkeys on real devices**: Windows Hello, iPhone, a security key (needs HTTPS and a hostname).
4. **MCP from Claude**: connect Claude Code / Claude Desktop with a token and run the tools.
5. **Desktop app**: Windows code signing (needs a certificate); turn on self-update by adding the updater key (see README).
6. **More**: replicas, multiple servers in one panel, Compose services that need a build.
7. **Restore the panel from its backup in the dashboard**: today it is manual (see README).

## Known limits

- The panel controls Docker on the server, which equals root. Anyone who can sign in owns the server.
- Disk can't be capped per container in a normal Docker setup; it is shown and alerted on.
- Railpack's `prepare --env` puts variable values in process arguments during a build.
- A quick tunnel's address changes every time it starts; use your own tunnel token for a fixed address.
