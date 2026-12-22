<div align="center">

# OSS Railway

**Deploy apps and databases on your own server, the way you would on Railway.**

Open source · self-hosted · one command to install · one Go binary, one SQLite file, no telemetry

[![release](https://img.shields.io/github/v/release/KumarRoushan9234/OSS-Railway)](https://github.com/KumarRoushan9234/OSS-Railway/releases) [![ci](https://github.com/KumarRoushan9234/OSS-Railway/actions/workflows/ci.yml/badge.svg)](https://github.com/KumarRoushan9234/OSS-Railway/actions/workflows/ci.yml) [![license](https://img.shields.io/github/license/KumarRoushan9234/OSS-Railway)](LICENSE)

[Website](https://kumarroushan9234.github.io/OSS-Railway/) · [Docs](https://kumarroushan9234.github.io/OSS-Railway/docs.html) · [Roadmap](docs/ROADMAP.md) · [Security](SECURITY.md)

<a href="https://kumarroushan9234.github.io/OSS-Railway/#demo"><img src="docs/demo.gif" alt="Demo of the OSS Railway dashboard" width="840"></a>

[Watch the demo video](https://kumarroushan9234.github.io/OSS-Railway/#demo)

</div>

> **Alpha.** It runs well and passes its tests, but it has not had a long run on real servers. Don't put anything critical on it yet. [What is tested and what isn't](docs/ROADMAP.md).

## Install

On a Linux server (Ubuntu, Debian, RHEL, Fedora, Rocky, Alma; x86-64 or ARM64), as root:

```bash
curl -fsSL https://raw.githubusercontent.com/KumarRoushan9234/OSS-Railway/main/install.sh | sh
```

Or from your own computer over SSH:

```bash
npx oss-railway setup root@YOUR_SERVER_IP
```

For clouds without root logins (Azure, Oracle, AWS), use the login user and your key file. The user needs passwordless `sudo`, which those images have:

```bash
npx oss-railway setup azureuser@YOUR_SERVER_IP -i path/to/key.pem
```

It installs Docker if needed, starts the panel and Caddy, and prints a dashboard address and a one-time setup code. Open the address, enter the code, create your account, deploy. The installer only adds rules to a firewall that is already on, and never touches containers it didn't create.

## Why this one

It is small. The panel and its proxy use about **41 MB** of memory idle, so they fit beside your apps on a cheap server.

| | OSS Railway | Dokploy | Coolify |
|---|---|---|---|
| Idle memory | 41 MB | about 350 MB | 500 MB to 1.2 GB |
| Several servers from one panel | no | yes | yes |
| Maturity | alpha | established | established |

Ours is one reading on Docker Desktop; the others are third-party figures. Sources and how to measure: [docs/COMPARISON.md](docs/COMPARISON.md).

## What you get

**Deploy**
- From GitHub (push to deploy, private repos too), any Git URL, a Docker image, or a folder: `npx oss-railway up`
- No Dockerfile needed: [Railpack](https://railpack.com) detects Node, Python, Go, PHP, Ruby, Java, Rust, .NET, Elixir and more
- Safe deploys: a new version takes visitors only once it is healthy; one-click rollback; cancel a running deploy
- Build, pre-deploy (a migration, say) and start commands; a failed pre-deploy leaves the running version in place
- Docker Compose import, pull request previews, private registry logins, cron jobs, volumes, one-click templates (n8n, Uptime Kuma, Umami, Ghost, Vaultwarden, Gitea)

**Data**
- Postgres, MySQL, Redis and MongoDB in one click, linked to apps with `${{db.DATABASE_URL}}`
- Daily backups, one-click restore, copies to S3 or Cloudflare R2
- A weekly restore test: every newest backup is restored into a throwaway database, and you hear about it if it fails

**Run**
- Automatic HTTPS through Caddy, with a free `name.<ip>.sslip.io` address until you add a domain
- Projects with their own private networks; copy one to make a staging environment
- Live build and runtime logs, CPU, memory, network and disk per service, limits applied live
- Alerts by email, Telegram, Slack, Discord or webhook; uptime checks and a public status page
- Web terminal into any running container (admins, browser only)
- Adopt containers that were already running, without rebuilding them (admins only)

**Control**
- Team accounts (admin, member, viewer), two-factor, passkeys, audit log
- AI agents through API tokens and an MCP endpoint (`/api/mcp`, 37 tools); tokens can require your approval, and freeze windows hold deploys
- "Explain with AI" on failed deploys, using Ollama or any OpenAI-compatible API
- Remote access through a Cloudflare Tunnel, and a desktop app (Windows, Linux) to manage many servers

## Status

| Part | State |
|---|---|
| Deploys, databases, logs, metrics, alerts, backups | Working, tested locally |
| GitHub connection and push-to-deploy | Working, tested end to end |
| Health-gated deploys, commands, cancel, folder deploy, projects, terminal, approvals, restore tests | Working, tested on real Docker |
| Two-factor, passkeys, tokens, audit log | Working; passkeys not yet on a real device |
| One-line install, HTTPS, update by re-running | Tested on one Azure Ubuntu 24.04 VM (an earlier release; that VM no longer exists) |
| Other distros, ARM servers, 1 GB servers, private registries, desktop app on the latest version | **Not tested yet** |

Details: [docs/ROADMAP.md](docs/ROADMAP.md) and [docs/TEST-CHECKLIST.md](docs/TEST-CHECKLIST.md).

## Security

The panel controls Docker on your server, which is the same as root access. Use a strong password, turn on two-factor or a passkey, and keep the dashboard on HTTPS. Releases are signed, and the panel checks the signature before it updates itself. Pull request previews get only the variables you name `PREVIEW_…`, never the production ones. Report problems privately: [SECURITY.md](SECURITY.md).

## Restore the panel

Server → Panel backups → Download gives a `.tar.gz` with the panel's database and key. On a new server, install OSS Railway, then:

```bash
docker stop ossr-panel
docker run --rm -v ossr-data:/data -v "$PWD":/b alpine sh -c 'rm -f /data/ossr.db-wal /data/ossr.db-shm && tar xzf /b/panel-*.tar.gz -C /data'
docker start ossr-panel
```

Then deploy each service and load each database from its own backup.

## Develop

You need Docker and Node 24.

```bash
docker build -t oss-railway:dev .
docker network create ossr
docker run -d --name ossr-panel --network ossr --restart unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock -v ossr-data:/data \
  -v /proc:/host/proc:ro -v /:/host/root:ro \
  --cap-add SYS_PTRACE --add-host host.docker.internal:host-gateway oss-railway:dev
docker exec ossr-panel cat /data/setup-code
```

Open http://localhost, enter the code, create an account. Apps get `name.localhost` addresses. For the dashboard with instant reload, run `cd web && npm ci && npm run dev` and open http://localhost:5176. Before pushing:

```bash
sh scripts/check.sh
```

The layout and conventions are in [CONTRIBUTING.md](CONTRIBUTING.md). The desktop app lives in `desktop/` ([Tauri](https://tauri.app); build the dashboard first, then `cd desktop && cargo run`).

## Releases

Every push to `main` that passes the checks is released: Linux binaries, the panel image at `ghcr.io/kumarroushan9234/oss-railway`, desktop installers and the `oss-railway` npm package. The version comes from commit messages (`feat:` raises the minor number, anything else the patch). Pushes that only change docs or the website don't release. The website in `site/` is published to GitHub Pages. Desktop updates need the updater key set up as set up: generate it with `npx @tauri-apps/cli signer generate -w ~/.tauri/oss-railway.key`, put the `.pub` file's contents in `desktop/updater.pub`, and add the private key and its password as the repository secrets `TAURI_SIGNING_PRIVATE_KEY` and `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`.

## Contributing

Issues and pull requests are welcome. This is a one-person project in early development, so expect slow replies and big changes.

## License

[Apache-2.0](LICENSE)
