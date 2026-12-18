# AGENTS.md

## Build order: web UI before Go

The Go binary embeds the built web UI from `internal/webui/dist` via
`go:embed` (`internal/webui/embed.go`). That directory is **generated and
gitignored** — a fresh checkout does not contain it, and it must never be
committed.

Before running plain Go commands such as `go build ./...`, `go test ./...`,
`go vet ./...`, or `go run ./cmd/sandboxd`, build the web app first:

```bash
make web
# or: cd web && npm ci && npm run build && cd ..
```

`make build` and `make test` already depend on `make web`, so they are safe
from a fresh checkout. A bare `go build`/`go test` without the web build fails
with an embed error about `internal/webui/dist`.

Docker does not need a host web build: `docker/Dockerfile` builds the UI in
its `web-builder` stage and embeds that fresh output in the Go build stage.
`.dockerignore` excludes any host `internal/webui/dist`.

## Web UI

- Source lives in `web/` (SvelteKit + shadcn-svelte + `horizon-layout`).
- Build output is written to `internal/webui/dist` by `npm run build` (which
  cleans the directory first) and is ignored by `.gitignore`.
- Useful checks in `web/`: `npm run check` (`svelte-check`) and `npm test`
  (pure helper tests).
- Do not commit `internal/webui/dist` or `web/node_modules`.

## Containers

- `docker-compose.yml` defines the active stack (`sandboxd` + optional
  `cloudflare-tunnel` profile) with named persistent volumes for `/workspace`
  and `/home/agent`.
- Do not tear down or modify the active container unless explicitly asked. For
  temporary testing, use a separate compose project name and an override file
  with a unique container name/port/image tag; never run `down -v` against the
  active project.
- Updating an active container should rebuild the `sandboxd` service only
  (`docker compose -p agent-computer -f docker-compose.yml up -d --build
  --no-deps sandboxd`), preserving the named volumes; verify data and health
  before/after.
