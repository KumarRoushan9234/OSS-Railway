# Comparison

Checked 2026-12-22. Only the OSS Railway figure was measured by this project. The others come from the sources listed and were not reproduced here.

| | OSS Railway | Coolify | Dokploy | CapRover |
|---|---|---|---|---|
| Idle memory of the platform | 41 MB (measured) | 500 MB to 1.2 GB (third party) | about 350 MB (third party) | not checked |
| Documented minimum server | none set yet | 2 GB RAM, 2 cores | 2 GB RAM | 1 GB RAM |
| Several servers | no | yes | yes | yes |
| Git providers | GitHub app; any public Git URL | GitHub, GitLab, Bitbucket, Gitea | GitHub, GitLab, Bitbucket, Gitea | webhooks |
| One-click templates | 6 | hundreds | hundreds | yes |
| Maturity | alpha, one person | established | established | established |

Where OSS Railway differs: a small footprint, weekly restore tests of backups, approval holds and freeze windows for AI agent tokens, and adopting containers that were already running. We did not check whether the others offer the last three.

## Measure it yourself

On a server with the panel installed and nothing else deploying:

```bash
docker stats --no-stream ossr-panel ossr-caddy
```

The 41 MB was 28 MB for the panel and 13 MB for Caddy, on Docker Desktop for Windows (WSL2) just after start. It is one reading, not a long-run average.

## Sources

- https://coolify.io/docs/start-with-self-hosted
- https://docs.dokploy.com/docs/core/installation
- https://coolify.io/compare/coolify-vs-dokploy-vs-caprover-vs-dokku-vs-kamal (written by the Coolify team)
- https://www.virtua.cloud/learn/en/concepts/coolify-vs-dokploy-self-hosted-paas (third-party idle memory figures)
