# Test checklist

Full pass on the VM panel (v0.7.0) on 2026-12-09. Test services were named `it-*` and deleted afterwards.

`[x]` passed · `[ ]` not tested (reason given) · **Fixed** = bug found by this pass, fixed in the next release

## Panel
- [x] One-click update 0.6.1 → 0.7.0 (backup taken first, came back in under 10 s)
- [x] Panel backup
- [x] Server info, host metrics, overview
- [x] Public status page `/status`
- [x] MCP endpoint `/api/mcp` lists tools for AI agents
- [x] API token: admin rights, rejected once deleted
- [x] Browser-only routes refuse tokens: tokens, sessions, 2FA, passkeys, team, dashboard tunnel

## App from an image (`nginx:alpine`)
- [x] Deploys and runs; HTTPS URL serves the page
- [x] Set and read environment variables
- [x] Redeploy; deployments listed; build log readable
- [x] Runtime logs stream live
- [x] Metrics and resources
- [x] CPU 0.5 and memory 128 MB applied; a 1 MB limit is refused
- [x] Restart, stop, start; URL serves again
- [x] Roll back to the previous deployment
- [x] Volume mounted (`it-vol`)

## App from GitHub
- [x] Repositories listed (7)
- [x] Railpack build, runs, HTTPS URL answers
- [x] Deployment shows the commit

## Databases: Postgres, MySQL, Redis, Mongo
- [x] Each starts and gets its connection variables
- [x] Backup has data, downloads, restores, and the database runs after restore
- [x] Backups listed on the Off-site backups page

## Cron
- [x] Create, next run computed, run now, output captured (`it-cron-ok`)
- [x] Pause; a bad schedule is refused; delete

## Templates and Compose
- [x] Uptime Kuma template runs and its URL answers
- [x] Compose import: plan, create, both services run

## Public app tunnel
- [x] Start gives a `trycloudflare.com` address that serves the app (API and dashboard button)
- [x] Listed on Remote access
- [x] Still serves after a redeploy
- [x] Refused for databases with a clear message
- [x] Stop removes it

## Local connections (desktop app)
- [x] Redis, Postgres, MySQL, Mongo and an app reachable through the panel
- [x] Connect opens `127.0.0.1:<port>`: Redis answers, Postgres answers, the app serves its page
- [x] Stop closes the port
- [x] "Open" sends `http://127.0.0.1:<port>` to the system browser
- [x] Each connection is recorded in Activity

## Desktop app (0.7.0 code, through the app's own proxy, against the VM)
- [x] Dashboard opens with a token; back to All servers
- [x] All 13 settings pages load with real data
- [x] GitHub page shows connected state, 7 repositories; links go to the system browser
- [x] Account, Security and Team show "Open in browser"; it opens the right page
- [x] Activity search and row details; Alerts history; Status page uptime row
- [x] Long names truncate at 375, 768, 1280 and 1920 px
- [x] Alerts, Daily report, Status page, Off-site backups, Activity, Remote access: no horizontal scroll at 375 to 1920 px, light and dark
- [x] No page errors

## Uptime and alerts
- [x] Uptime check on `/`: up, 100 %, response time recorded
- [x] Alert history with kind and service; daily report preview

## Cleanup
- [x] All `it-*` services, containers, volumes, tunnels, Caddy routes and test images removed
- [x] Your services untouched: n8n, n8n-db, oss-railway-test-app, kx-*, keiro-*

## Bugs found and fixed (in the next release)
- **Fixed: every deploy dropped requests to every site and the dashboard.** Caddy routed to each deploy's container name, so each deploy reloaded Caddy, and a reload resets connections mid-handshake. 10 of 165 requests failed over 3 redeploys. Caddy now routes to the app's network alias, which stays the same across deploys, and an unchanged config is not reloaded: 0 of 2704 failed over 5 redeploys. Creating or deleting a service, or changing a domain, still reloads Caddy (a Caddy limitation).
- **Fixed: deleting an app left its built images on disk.** They are now removed with the service.
- **Fixed: on phones, long Activity and Alerts titles ran under the time.** They now wrap.
- **Fixed: a deployment's build time and age ran together** ("6s 8h ago"). Now "6s · 8h ago".

## Not tested
- [ ] Email, Telegram, Slack, Discord and webhook alerts, and sending the daily report: no channel is set up
- [ ] Off-site upload to S3: no storage is set up
- [ ] AI explain: the AI setting points to Ollama on the server, which is not running
- [ ] Sign-in, password, 2FA, passkeys, sessions, API token management, team invites, dashboard tunnel: browser-only, they need your own sign-in
- [ ] App from a public Git URL, PR preview environments, adopting an existing container
- [ ] The installed desktop app itself (it is still 0.6.1); the same code was tested through its proxy
- [ ] The system browser actually opening (the request to open it was checked, not the window)
