# OSS Railway

Deploy apps and databases on your own server, the way you would on [Railway](https://railway.com). Open source, self-hosted, one command to install.

> **Work in progress.** I'm still building this. It runs well on my machine and passed my tests, but it hasn't had a long run on real servers yet. Expect rough edges, and don't put anything critical on it. See [what's tested and what isn't](docs/ROADMAP.md).

**Website and docs:** https://kumarroushan9234.github.io/OSS-Railway/

## Install

On a Linux server (Ubuntu, Debian, RHEL, Fedora, Rocky, Alma; x86-64 or ARM64) as root:

```bash
curl -fsSL https://raw.githubusercontent.com/KumarRoushan9234/OSS-Railway/main/install.sh | sh
```

Or from your own computer over SSH:

```bash
npx oss-railway setup root@YOUR_SERVER_IP
```

Clouds that don't allow root logins (Azure, Oracle, AWS) work too: use the login user and your key file. The user needs passwordless `sudo`, which those images have.

```bash
npx oss-railway setup azureuser@YOUR_SERVER_IP -i path/to/key.pem
```

It installs Docker if needed, starts the panel and Caddy, and prints a dashboard address and a one-time setup code. Open the address, enter the code, create your account, and deploy.

The installer only adds rules to a firewall that is already on, and never touches containers it didn't create.

## What you get

- **Deploy from GitHub** (push to deploy, private repos too), any public Git URL, or a Docker image
- **No Dockerfile needed**: [Railpack](https://railpack.com) detects Node, Python, Go, PHP, Ruby, Java, Rust, .NET, Elixir and more
- **Databases in one click**: Postgres, MySQL, Redis, MongoDB, linked to apps by dragging a line or with `${{db.DATABASE_URL}}`
- **Automatic HTTPS** through Caddy, with a free `name.<ip>.sslip.io` address until you add your own domain
- **Safe deploys**: a new version takes visitors only once it is healthy (its port, or a health check path you set), one-click rollback, cancel a running deploy
- **Build, pre-deploy and start commands**: a failed pre-deploy command (a migration, say) leaves the running version in place
- **Deploy a folder without Git**: `npx oss-railway up` sends the folder you are in; `.env` files and `node_modules` stay on your computer
- **Private images**: save registry logins once, encrypted
- **Projects and environments**: each project has its own private network, so its apps can't reach another project's databases; copy a project to make a staging one
- **Web terminal**: a shell in any running container, for admins in the browser
- **Approvals and freeze windows**: mark an agent's token "needs approval" and it can only read and ask for deploys; set weekly windows when deploys wait for an admin
- **Restore tests**: once a week every newest backup is restored into a throwaway database, and you hear about it if it fails
- **Docker Compose import**: paste a `docker-compose.yml`; image services, ports, variables, volumes and start order come across, and services reach each other by their Compose names
- **Pull request previews**: each pull request on a GitHub service gets its own copy at its own address, rebuilt on every push and removed when the pull request closes (forks are never built)
- **Team accounts**: invite people with a one-time link as admin, member (deploys and edits) or viewer (read-only)
- **Canvas dashboard**: services as cards you drag around, side panels, `Ctrl+K` search, themes
- **Adopt what's already running**: containers that were on the server before (plain `docker run` or a whole Compose project) show on the canvas; one click adopts them for logs, metrics, crash alerts, restart/stop/start and CPU/memory limits, without rebuilding or changing them
- **Server view**: the system (OS, kernel, CPU model, memory, swap, disk, uptime, load, Docker, Caddy, Railpack and panel versions), every listening port with its process and container, every container on the machine (even ones you started by hand), volumes and disk use
- **CPU and memory limits** per service (Metrics tab), applied live to apps and databases, with suggestions from real usage and a warning when limits add up to more than the server has
- **Server stats**: click the stats in the corner for the whole machine: CPU, memory, network over 1h/24h/7d, capacity, every container's usage, and the system
- **Logs and metrics**: live build and runtime logs, searchable for 7 days; CPU, memory, network and disk per service
- **Alerts** by email, Telegram, Slack, Discord or any webhook for crashes, out-of-memory kills, failed deploys, backups and cron jobs, apps going down, full disks; per service: all, failures only, or off; a daily report
- **Uptime checks and a status page**: each app's public address checked every minute, 30 days of history, and an optional public `/status` page
- **Backups you can restore**: Postgres, MySQL, Redis, MongoDB and app volumes, daily or on demand, restored in one click, copied to S3 or Cloudflare R2
- **Cron jobs, volumes and templates**: scheduled commands in your app's image, persistent folders, and one-click n8n, Uptime Kuma, Umami, Ghost, Vaultwarden and Gitea
- **Updates from the dashboard**: the panel checks for new releases, updates in one click and goes back to the old version if the new one does not start; it backs up its own data daily
- **Sign-in security**: two-factor with any authenticator app, recovery codes, an emailed link if you lose your phone, passkeys, password change, audit log of every change
- **AI agents**: API tokens and an MCP endpoint (`/api/mcp`, 37 tools) so Claude and other agents can monitor, deploy, restart, roll back, set variables, limits, volumes, cron jobs, uptime checks and alert rules, restore backups, create apps from templates, import Compose files, turn on pull request previews, and adopt containers. Claude Desktop connects through `npx oss-railway mcp`
- **AI log analysis**: "Explain with AI" on failed deploys, using Ollama on your own machine or any OpenAI-compatible API
- **Remote access and tunnels**: the dashboard through a Cloudflare Tunnel with no public IP or open ports; any app at its own `https://<words>.trycloudflare.com` address in one click; and, in the desktop app, a port on your computer that reaches any service on the server (open the database in TablePlus or `psql` without publishing it)
- **Settings as pages**: Alerts (channels and full history), Daily report (today's report, send now), Status page (with every app's uptime), Off-site backups (storage and every backup's copy), Activity (search, filters, details) each have their own page
- **Desktop app** (Windows, Linux) to manage many servers from your computer

Everything stays on your server: one Go binary, one SQLite file, no telemetry.

## Status

| Part | State |
|---|---|
| Deploys, databases, logs, metrics, alerts, backups | Working, tested locally |
| GitHub connection and push-to-deploy | Working, tested end to end |
| Two-factor, passkeys, tokens, audit log | Working, tested locally; passkeys not yet on a real device |
| AI analysis (Ollama) and remote access (Cloudflare Tunnel) | Working, tested locally |
| Desktop app | Works; installers are unsigned |
| One-line install, HTTPS with Let's Encrypt, update by re-running | Working: tested on one Azure Ubuntu 24.04 VM, running beside other services |
| Other Linux distros, ARM servers, 1 GB servers | **Not tested yet** |
| Telegram, Slack and Discord messages, MCP from a real Claude app, the one-click panel update | **Not tested yet** |

Full list: [docs/ROADMAP.md](docs/ROADMAP.md).

## Restore the panel

Server → Panel backups → Download gives a `.tar.gz` with the panel's database and its key. On a new server, install OSS Railway, then:

```bash
docker stop ossr-panel
docker run --rm -v ossr-data:/data -v "$PWD":/b alpine sh -c 'rm -f /data/ossr.db-wal /data/ossr.db-shm && tar xzf /b/panel-*.tar.gz -C /data'
docker start ossr-panel
```

Your account, services, variables and settings come back. Then deploy each service, and load each database's data from its own backup.

## Security

The panel controls Docker on your server, which is the same as root access. Use a strong password, turn on two-factor or a passkey, and keep the dashboard on HTTPS. Report problems privately: see [SECURITY.md](SECURITY.md).

## Try it locally

You need Docker (Docker Desktop is fine) and Node 24.

```bash
docker build -t oss-railway:dev .
docker network create ossr
docker run -d --name ossr-panel --network ossr --restart unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock -v ossr-data:/data \
  -v /proc:/host/proc:ro -v /:/host/root:ro \
  --cap-add SYS_PTRACE --add-host host.docker.internal:host-gateway oss-railway:dev
docker exec ossr-panel cat /data/setup-code
```

Open http://localhost, enter the setup code and create an account. Apps get `name.localhost` addresses.

Work on the dashboard with instant reload (keep the panel above running):

```bash
cd web && npm ci && npm run dev
```

Then open http://localhost:5176. Run every check before pushing:

```bash
sh scripts/check.sh
```

## Desktop app

`desktop/` is a [Tauri](https://tauri.app) app. Add each server with its dashboard address and an API token (Settings → API tokens); tokens are kept in your system keychain. "Open dashboard" shows the server's full dashboard in the same window, already signed in (the back arrow returns to your servers): the app serves it on a private local address and adds the token to each request, so the page never sees it. With an admin's full-access token you control everything except sign-in security (password, two-factor, passkeys, API tokens), the team, the dashboard tunnel and connecting GitHub: those pages have an "Open in browser" button, and links to other sites open in your browser too. In Settings → Remote access (or a service's Settings tab), "Connect" opens a port on 127.0.0.1 that reaches the service on the server, through the panel over HTTPS. Closing the window keeps the app in the tray, where it notifies you of new alerts from every server.

```bash
cd web && npm ci && npm run build   # the app bundles the dashboard
cd ../desktop && cargo run
```

Installers are built for every release. The app updates itself from GitHub releases once the project's updater key is set up: generate it with `npx @tauri-apps/cli signer generate -w ~/.tauri/oss-railway.key`, put the `.pub` file's contents in `desktop/updater.pub`, and add the private key and its password as the repository secrets `TAURI_SIGNING_PRIVATE_KEY` and `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`.

## Releases

Every push to `main` that passes the checks is released automatically: the next version comes from commit messages (`feat:` raises the minor number, anything else the patch number), then a GitHub Release with Linux binaries, the panel image at `ghcr.io/kumarroushan9234/oss-railway`, desktop installers and the `oss-railway` npm package. Pushes that only change docs or the website don't release. The website in `site/` is published to GitHub Pages.

## Contributing

Issues and pull requests are welcome, but this is a one-person project in early development, so expect slow replies and big changes. Start with [CLAUDE.md](CLAUDE.md) for the layout and commands.

## License

[Apache-2.0](LICENSE)
