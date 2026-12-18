# sandboxd

`sandboxd` is a single-binary Go daemon that runs inside a Docker container and
gives AI agents an isolated computer to work in — files, shell, and code
execution over MCP (Model Context Protocol) — paired with an embedded web UI
(file manager + multi-tab terminal) for human inspection and intervention.

- **For agents:** MCP Streamable HTTP endpoint at `/mcp` with `files`, `shell`,
  and `code` tool groups that can be enabled/disabled independently.
- **For humans:** a Svelte 5 web UI at `/ui/` with a file manager, a multi-tab
  Monaco editor (inline image/SVG/PDF/video previews, binary-info panel), and
  persistent multi-tab terminals (real PTYs).
- **Auth (v1):** shared Bearer API key for MCP and the web UI (session cookie for
  the browser). The daemon refuses to start in bearer mode with no keys configured.

```text
AI agent / MCP client ──Bearer──▶ POST /mcp ─┐
Human browser         ──cookie──▶ /ui/ + REST/WS API ─┼─▶ sandboxd ─▶ /workspace, shell, code
                                                      ┘
```

---

## Quick start (Docker, recommended)

Prerequisite: Docker (Desktop on Windows/macOS, engine on Linux).

```bash
# 1. Build the image (multi-stage: Node builds the UI, Go builds the binary).
#    AGENT_PASSWORD enables password-protected sudo for apt; omit it to leave
#    the agent account locked (sudo disabled).
docker build -f docker/Dockerfile \
  --build-arg AGENT_PASSWORD='replace-with-a-sudo-password' \
  -t sandboxd:latest .

# 2. Run it (loopback-only port publish; workspace persisted in a named volume).
#    Pick a real secret for SANDBOX_API_KEY — anyone with the key controls the sandbox.
docker run --rm -it --name sandboxd \
  -p 127.0.0.1:8080:8080 \
  -e SANDBOX_API_KEY='replace-with-a-long-random-secret' \
  -v sandboxd-workspace:/workspace \
  sandboxd:latest
```

On Windows (PowerShell) the same `docker run` works; for a host-folder workspace
use `-v C:\path\to\workspace:/workspace` instead of the named volume.

Or with Docker Compose ([`docker-compose.yml`](docker-compose.yml) — builds the
image, publishes loopback `8080` (override with `SANDBOX_PORT`), persists the
workspace in a named volume, health-checks `/healthz`, and mounts
[`config.example.yaml`](config.example.yaml) as `/etc/sandboxd/config.yaml`
(edit that file — or point the mount at your own `./my-config.yaml` — then
`docker compose up -d` to apply; `SANDBOX_*` env vars still override YAML):

```bash
SANDBOX_API_KEY='replace-with-a-long-random-secret' docker compose up --build -d
docker compose ps        # wait for "(healthy)"
docker compose down      # stop (the workspace volume is kept)
```

`SANDBOX_API_KEY` is required by Compose (no default — set it in `.env` or
the shell). The Cloudflare Tunnel service is opt-in so a plain
`docker compose up` stays loopback-only:
`docker compose --profile tunnel up --build -d` (with
`CLOUDFLARE_TUNNEL_TOKEN` set in `.env`).

Sudo for OS package installs is password-protected. To enable it, set
`SANDBOX_AGENT_PASSWORD` in `.env` (Compose passes it to the image build as
`AGENT_PASSWORD`), or pass `--build-arg AGENT_PASSWORD='…'` to `docker build`.
Without it the `agent` account stays locked and `sudo` cannot authenticate.
`make docker-build` passes `SANDBOX_AGENT_PASSWORD` as the same build arg when
set in the environment. The password is baked at build time, so changing it
requires rebuilding the image.

Then:

```bash
# Health check (no auth needed)
curl http://127.0.0.1:8080/healthz        # → ok

# Open the web UI and log in with your API key
# http://127.0.0.1:8080/ui/
```

Stop with `Ctrl+C` (foreground) or `docker stop sandboxd`.

### Run with `make`

```bash
make docker-build
SANDBOX_API_KEY='your-secret' make docker-run   # binds 127.0.0.1:8080, mounts ./workspace
```

(`make docker-run` uses a clearly-marked dev-default key if you don't pass one —
always override it.)

---

## Run without Docker (local development)

Prerequisites: **Go 1.25+**, **Node 22.17+** (the Docker web build uses Node 24) and npm.
For `code_run` and the shell tools you'll also want `bash`, `python3`, `node`,
`go`, and optionally `ripgrep` (`rg`) — `grep` falls back to a pure-Go search
when `rg` is missing.

```bash
# Required first: build the web UI into internal/webui/dist, which the Go
# binary embeds. That output is generated and gitignored, so a fresh checkout
# does not contain it. Skip this if you use `make build`, which runs both steps.
cd web && npm ci && npm run build && cd ..

# Configure: env var or a config file (see Configuration below)
export SANDBOX_API_KEY='dev-secret-123'

# Build and run the single binary (requires the web build above)
go build -o sandboxd ./cmd/sandboxd
./sandboxd
```

Defaults assume Linux paths (`/workspace`, `/bin/bash`). On Windows/macOS, point
them at your machine, e.g.:

```bash
SANDBOX_SERVER_WORKSPACE_DIR="$PWD/workspace" SANDBOX_SERVER_LOG_DIR="$PWD/logs" ./sandboxd
```

> **Platform note:** the product target is Linux (Docker). On a Windows host the
> daemon builds and mostly works, but PTY sessions and process-group kills use
> fallbacks — use Docker (or WSL2) for the real terminal semantics.

---

## Configuration

Precedence: **built-in defaults → YAML file → `SANDBOX_*` environment variables.**

- YAML path: `$SANDBOX_CONFIG`, else `/etc/sandboxd/config.yaml` if it exists.
  Start from [`config.example.yaml`](config.example.yaml).
- Fails fast at startup if `auth.mode: bearer` and no API keys are configured.

| Setting | YAML | Environment variable | Default |
|---|---|---|---|
| Listen address | `server.listen` | `SANDBOX_SERVER_LISTEN` | `:8080` |
| Workspace dir | `server.workspace_dir` | `SANDBOX_SERVER_WORKSPACE_DIR` | `/workspace` |
| Shell job log dir | `server.log_dir` | `SANDBOX_SERVER_LOG_DIR` | `/tmp/sandboxd-logs` |
| Auth mode (`bearer`\|`none`) | `auth.mode` | `SANDBOX_AUTH_MODE` | `bearer` |
| API keys (comma-separated) | `auth.api_keys` | `SANDBOX_API_KEY` (alias `SANDBOX_AUTH_API_KEYS`) | — |
| Files tools enabled | `tools.files.enabled` | `SANDBOX_TOOLS_FILES_ENABLED` | `true` |
| Allow paths outside workspace | `tools.files.allow_external_paths` | `SANDBOX_TOOLS_FILES_ALLOW_EXTERNAL_PATHS` | `true` |
| Shell tools enabled | `tools.shell.enabled` | `SANDBOX_TOOLS_SHELL_ENABLED` | `true` |
| Shell binary | `tools.shell.shell_bin` | `SANDBOX_TOOLS_SHELL_BIN` | `/bin/bash` |
| Shell default timeout (ms) | `tools.shell.default_timeout_ms` | `SANDBOX_TOOLS_SHELL_DEFAULT_TIMEOUT_MS` | `120000` |
| Shell inline output cap (bytes) | `tools.shell.max_output_bytes` | `SANDBOX_TOOLS_SHELL_MAX_OUTPUT_BYTES` | `51200` |
| Extra agent PATH dirs (comma-separated; seeds the web UI Settings value) | `tools.shell.extra_path_dirs` | `SANDBOX_TOOLS_SHELL_EXTRA_PATH_DIRS` | _(empty)_ |
| Code tools enabled | `tools.code.enabled` | `SANDBOX_TOOLS_CODE_ENABLED` | `true` |
| Code default timeout (ms) | `tools.code.default_timeout_ms` | `SANDBOX_TOOLS_CODE_DEFAULT_TIMEOUT_MS` | `60000` |
| Code runtimes (comma-separated) | `tools.code.runtimes` | `SANDBOX_TOOLS_CODE_RUNTIMES` | `python3,node,go,rust,bash` |
| Web UI enabled | `tools.web_ui.enabled` | `SANDBOX_TOOLS_WEB_UI_ENABLED` | `true` |
| Max terminal tabs | `tools.web_ui.max_terminal_tabs` | `SANDBOX_TOOLS_WEB_UI_MAX_TERMINAL_TABS` | `10` |
| Max upload size per file (bytes, `0` = unlimited) | `tools.web_ui.max_upload_bytes` | `SANDBOX_TOOLS_WEB_UI_MAX_UPLOAD_BYTES` | `0` |

Disabling a tool group removes its tools from MCP `tools/list` entirely
(e.g. `SANDBOX_TOOLS_CODE_ENABLED=false` removes `code_run`). Disabling the web
UI removes `/ui/` and all `/api/v1/*` routes (except auth) with 404s.
`auth.mode: none` disables authentication entirely — **development only, never
expose it.**

### Agent shell PATH (web UI Settings)

The agent's shell tool runs `bash -c`, a non-interactive shell that never
reads `.bashrc` — so `export PATH=...` in `.bashrc` does **not** reach the
agent (it only affects interactive terminals). Instead, extra directories
can be prepended to `PATH` for everything sandboxd spawns for the agent
(shell tool, `code_run`, and newly opened terminals):

- **Web UI:** top bar **Settings** → *Agent shell PATH* — one absolute
  directory per line (`~` expands). Saves apply to the next command
  immediately (already-running shells keep their environment) and persist
  to `~/.sandboxd/agent-path.json` across restarts (in Docker that's the
  persistent `/home/agent` volume). A persisted UI value wins over the
  config/env seed below at startup.
- **Config:** seed the same list declaratively with
  `tools.shell.extra_path_dirs` / `SANDBOX_TOOLS_SHELL_EXTRA_PATH_DIRS`
  (see table above).

---

## Authentication

One shared mechanism for MCP, REST, and WebSocket:

- **API clients:** `Authorization: Bearer <key>` header. Multiple keys are
  supported (comma-separated in `SANDBOX_API_KEY`); keys are compared in
  constant time against SHA-256 hashes.
- **Browser:** open `/ui/`, enter the key at the login gate. The UI calls
  `POST /api/v1/auth/login` with JSON `{"api_key": "<key>"}` and receives an
  `HttpOnly; SameSite=Strict` session cookie (`sandboxd_session`, 12 h).
  `GET /api/v1/auth/status` reports session validity; `POST /api/v1/auth/logout`
  clears the cookie (requires auth). Rotating keys invalidates existing sessions.

Unauthenticated requests to protected routes get `401`. `GET /healthz` and the
static `/ui/` assets are the only unauthenticated surfaces — static assets
contain no secrets; every API route stays protected.

---

## Using MCP (agents and clients)

Endpoint: `POST http://127.0.0.1:8080/mcp` (Streamable HTTP transport) with the
Bearer header. Most MCP clients accept a server entry like:

```json
{
  "mcpServers": {
    "sandboxd": {
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer <your-api-key>" }
    }
  }
}
```

Clients that cannot set an `Authorization` header may pass the key as a query
parameter instead: `POST http://127.0.0.1:8080/mcp?api_key=<your-api-key>`.
Query-key auth applies to `/mcp` only — REST (`/api/v1/*`) and the web UI still
require the Bearer header or session cookie. Query strings are often captured in
server logs, proxy logs, and browser history, so prefer the header where
possible and treat such URLs as secrets.

The daemon also keeps a short in-memory feed of MCP activity (client
connections and tool calls with started/completed/failed status, durations,
and truncated argument/result summaries — never full payloads). It holds
only the last ~500 events, is cleared on restart or via the Monitor panel's
Clear button, and covers MCP traffic only: REST/web UI actions are not
recorded. See **Monitor** under [Web UI](#web-ui) below.

### Try it with curl

```bash
KEY='your-api-key'
BASE='http://127.0.0.1:8080/mcp'
HDRS=(-H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
      -H "Accept: application/json, text/event-stream")

# 1. Initialize — note the Mcp-Session-Id response header
curl -si -X POST "$BASE" "${HDRS[@]}" -d '{
  "jsonrpc":"2.0","id":1,"method":"initialize",
  "params":{"protocolVersion":"2025-06-18","capabilities":{},
            "clientInfo":{"name":"my-client","version":"0.1.0"}}}'
SID='<value of Mcp-Session-Id header>'

# 2. Acknowledge initialization
curl -X POST "$BASE" "${HDRS[@]}" -H "Mcp-Session-Id: $SID" \
  -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'

# 3. List tools
curl -X POST "$BASE" "${HDRS[@]}" -H "Mcp-Session-Id: $SID" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}'

# 4. Call a tool (code_run)
curl -X POST "$BASE" "${HDRS[@]}" -H "Mcp-Session-Id: $SID" -d '{
  "jsonrpc":"2.0","id":3,"method":"tools/call",
  "params":{"name":"code_run","arguments":{"language":"python","code":"print(6*7)"}}}'
# → {"stdout":"42\n","stderr":"","exit_code":0,...}
```

> PowerShell corrupts inline JSON quoting — write the payload to a file and use
> `curl.exe ... --data @payload.json` instead.

### Tool reference

#### `files` group (paths resolve against `workspace_dir`)

| Tool | Parameters | Behaviour |
|---|---|---|
| `read` | `path`*, `offset`, `limit` (default 2000) | Directory → sorted listing with sizes. Text → numbered lines, ≤2000 lines / 50 KiB per page, long lines truncated, pagination metadata. PNG/JPEG/GIF/WebP/PDF ≤ 20 MiB → returned inline; other binary or >20 MiB → clear error. |
| `glob` | `pattern`* (`**` supported), `path`, `hidden`, `limit` (100) | 30 s timeout, newest-mtime first, skips dot-dirs (incl. `.git`) unless `hidden:true`, reports truncation. |
| `grep` | `pattern`*, `path`, `include` (glob), `literal`, `caseSensitive` (true), `limit` (100) | ripgrep with 30 s timeout (pure-Go fallback). Returns `path:line: preview` (preview ≤500 chars). |
| `edit` | `path`*, `oldString`*, `newString`*, `replaceAll` | Exact-match replace; errors on 0 or ambiguous (>1 without `replaceAll`) matches; atomic write preserving permissions. |
| `write` | `path`*, `content`* | Creates parent dirs, atomic write, returns byte count. |
| `patch` | `patchText`* | `*** Begin Patch` format: Add/Update(+`*** Move to:`)/Delete files with `@@` hunks. Everything is validated before anything is written. |
| `delete` | `path`*, `recursive` | Refuses non-empty dirs without `recursive:true`; never deletes `/` or the workspace root. |

With `allow_external_paths: false`, paths escaping the workspace (including via
symlinks) are rejected; the default (`true`) allows absolute paths anywhere the
`agent` user can reach inside the container.

#### `shell` group

| Tool | Parameters | Behaviour |
|---|---|---|
| `shell` | `command`*, `workdir`, `timeout` (ms, default 120000), `background` (false) | Foreground: runs `shell_bin -c`, whole process group killed on timeout; returns `exit_code`, `stdout_stderr`, `timed_out`, `duration_ms`, `log_path`. Inline output capped at `max_output_bytes` (50 KiB) with a truncation note; full output in `<log_dir>/<job_id>.log`. Background: returns `{job_id, pid, log_path, status:"running"}` immediately. |
| `shell_output` | `job_id`*, `offset`, `limit` | Job `status` (`running`\|`exited`), `exit_code` when finished, paginated output. |
| `shell_kill` | `job_id`*, `signal` (`TERM` default, or `KILL`) | Signals the job's process group. |
| `install_toolchain` | `name`* (`go`\|`node`\|`rust`) | Runs that toolchain's installer script (`/usr/local/lib/sandboxd/installers/install-<name>.sh`) as a background job and waits for it (collects the log tail in the result). Installs into `/home/agent` on already-configured PATH dirs, so the runtime is immediately usable by `code_run`/shells and persists on the home volume. Idempotent: reports `already_installed` when present; only one install runs at a time. Timeouts: 10 min (go/node), 15 min (rust). |

Background jobs are terminated when the daemon shuts down.

#### `code` group

| Tool | Parameters | Behaviour |
|---|---|---|
| `code_run` | `language`* (`python`\|`node`\|`go`\|`rust`\|`bash`), `code`*, `workdir`, `timeout` (ms, default 60000) | Writes the snippet to an isolated temp dir, runs it (`python3`, `node`, `go run`, `rustc`+run, `bash`), cleans up, returns `stdout`, `stderr`, `exit_code`, `duration_ms`. Languages whose runtime isn't in `tools.code.runtimes` are rejected. |

In the Docker image, Python 3.11 (+ pip/uv) and Bash are preinstalled, plus
common CLI tools (`git`, `ripgrep`, `jq`, `htop`, `sqlite3`, `tree`,
`make`/gcc via `build-essential`, and more; see the Dockerfile for the full
list). Go 1.25, Node 22 (+ npm/npx/corepack), and Rust (rustc/cargo) are
**installed on demand** — baking them in cost ~1GB of image — via the
`install_toolchain` tool (below) or the `install-go` / `install-node` /
`install-rust` commands in a shell. Installs land under `/home/agent`, so
they persist on the home volume across container recreations. Until a
toolchain is installed, `code_run` for that language reports the runtime as
not found.

---

## Web UI

Open `http://127.0.0.1:8080/ui/` and log in with the API key.

The UI is a SvelteKit single-page app built with shadcn-svelte components;
the editor area uses [horizon-layout](https://github.com/play-horizon/horizon-layout)
for VS Code-style tab groups and splits.

- **Sidebar tabs (left, resizable):** **Files**, **Monitor** and **Settings**
  share one sidebar. The sidebar remembers its active tab, width and collapsed
  state; hidden tabs stay mounted so the tree, Monitor list and unsaved
  Settings edits survive switching or collapsing.
  - **Files:** lazy directory tree with refresh, inline new file/folder and
    rename (F2), delete confirmation, download, Copy Path and a right-click
    context menu. Ctrl/Cmd+click toggles rows, Shift+click selects a visible
    range, and Ctrl/Cmd+A selects all visible rows; Ctrl/Cmd+C/X/V and
    Delete/Backspace (or the bulk bar shown for multi-selection) drive
    copy/cut/paste/move and delete with an overwrite confirmation on name
    collisions. New files open automatically. Uploads (file picker or
    drag-and-drop onto the tree/folder rows, including dropped folders) use a
    queue with progress, cancel and inline errors. Right-clicking empty space
    in the tree opens a menu to create a new file or folder (plus paste,
    refresh and select all); right-clicking a row opens its actions, with
    Copy/Cut enabled for the current selection and **Open in Terminal** on
    folders (starts a terminal tab with that folder as its working directory).
    Tree keyboard navigation:
    arrows move/expand/collapse, Enter opens, F2 renames, Delete deletes.
  - **Monitor:** live MCP agent activity — client connections and tool calls
    with status badges, durations and expandable argument/result/error
    summaries. Polls `GET /api/v1/activity` every 2 s only while the tab is
    visible and the sidebar is expanded; returning catches up on missed
    events. Clear calls `DELETE /api/v1/activity`. The feed is in-memory only
    (last ~500 events; gone on restart) and covers MCP traffic only.
  - **Settings:** Agent shell PATH editor (extra directories prepended to
    `PATH` for agent commands and new terminals), with the effective PATH and
    persistence note, saved through `PUT /api/v1/settings/shell-path`.
- **Editor area (right-top):** file tabs with VS Code-style interactions:
  drag tabs to another group or pane edge to split, resize splits, use the tab
  list keyboard controls (arrows switch tabs, Shift+arrows reorder,
  Alt+arrows split, Ctrl+arrows move between groups), or use the group menu's
  Split Right / Split Down / Close Tab. Splitting (or Open to the Side)
  duplicates the same document into a second view so one file can be shown in
  two groups while sharing edits and save state. New tabs open in the
  last-focused group. A single click on a file in Files opens it as a
  replaceable preview tab: opening another file with a single click replaces
  it in place and closes the old one. Double-clicking the file in Files,
  double-clicking its tab, or making any edit pins the tab so it stays open;
  Ctrl/Cmd-click, Shift-click and Enter also keep files open. Unsaved tabs show a dot; closing the last view of a
  dirty document offers Save / Don't Save / Cancel. `Ctrl/Cmd+S` or the Save
  button writes the file. Each file view's info bar shows the full path and,
  for Markdown files, a **Preview** button beside Save: it opens a rendered
  Markdown preview in a split tab to the right (sanitized HTML, live update
  from the editor buffer, including unsaved edits) with an Edit button to
  return to the editor. In editable files, `Ctrl/Cmd+F` opens Monaco's find
  widget, `Ctrl+H` opens find-and-replace (with replace all, regex, match case
  and whole-word options), and the magnifier button in the info bar opens the
  same replace panel. Renaming or deleting an open file from Files retargets
  or closes its views. Images (including SVG), PDFs, videos and audio preview
  inline with typed blobs; binary and >10 MiB non-preview files show an info
  panel plus Download without being fetched.
- **Terminal panel (bottom, resizable, collapsible):** real PTY sessions with
  one tab per session. `+` or ``Ctrl/Cmd+Shift+` `` starts a new terminal (up to
  `max_terminal_tabs`); double-click/F2 renames; the close button kills a
  running shell after confirmation or removes an exited tab. Switching tabs,
  collapsing the panel or editing files keeps the session and xterm buffer
  alive; resizing the panel resizes the active PTY. Sessions live on the
  server, so **reloading the page reattaches live shells and scrollback**.
  Terminal links follow the xterm.js guide: hover shows the target, and
  **Ctrl+Click** (Cmd+Click on macOS) opens it — URLs in a new browser tab,
  file paths in the focused editor group (`src/main.go:42` jumps to line 42).
  Explicit OSC 8 hyperlinks work the same way; wrapped paths may not be
  detected as a single link.
- **Shortcuts and persistence:** `Ctrl/Cmd+B` toggles the sidebar,
  `Ctrl/Cmd+,` opens Settings, ``Ctrl/Cmd+` `` toggles the terminal panel.
  Workbench shortcuts are ignored while typing or while xterm has focus.
  Layout, open document paths (not unsaved contents), sidebar tab/widths and
  terminal order are saved per browser; explicit Sign out clears them. Dirty
  files trigger the browser's unload warning.

---

## REST API (scripts and integrations)

Base URL `/api/v1`; authenticate with the Bearer header or the session cookie.
JSON request/response bodies throughout.

| Area | Endpoints |
|---|---|
| Auth | `POST /auth/login` (public), `GET /auth/status` (public), `POST /auth/logout` |
| Files | `GET /files?path=` · `GET /files/content?path=(…&download=1)` · `PUT /files/content?path=` · `POST /files/mkdir` · `POST /files/upload?path=` (multipart) · `POST /files/rename` · `DELETE /files?path=&recursive=true` |
| Terminals | `GET /terminals` · `POST /terminals` (`title`, `cwd`) · `PATCH /terminals/{id}` (rename) · `DELETE /terminals/{id}` · `GET /terminals/{id}/ws` |
| Activity (Monitor) | `GET /activity?since=<seq>&limit=<n>` → `{events, latest_seq}` · `DELETE /activity` (clear) |

`PUT /files/content` creates any missing parent directories recursively
(so `PUT /files/content?path=mdir/sub/file.txt` works in one call; if a
parent component exists as a file it is rejected with 400 and nothing is
written). `POST /files/mkdir` likewise creates nested directories, and
`POST /files/upload` creates its destination directory if needed and
streams each file straight to disk with no cap by default; set
`max_upload_bytes` to limit the per-file upload size (413 beyond it). A
failed or aborted upload removes its partial file.

Terminal WebSocket protocol: **binary frames** are raw terminal I/O in both
directions; **text frames** are JSON control — client→server
`{"type":"resize","cols":120,"rows":40}`, server→client `{"type":"exit","code":0}`.
On connect the server replays recent scrollback (64 KiB ring buffer); closing
the socket never kills the shell.

---

## Installing packages inside the container

The daemon runs as the non-root `agent` user, with user-space toolchain paths
preconfigured (`NPM_CONFIG_PREFIX`, `PIP_USER=1`, `PIP_BREAK_SYSTEM_PACKAGES=1`,
`UV_CACHE_DIR`, `GOPATH`, `CARGO_HOME`, `RUSTUP_HOME` under `/home/agent`).
Go, Node, and Rust are installed on demand (see below) into those same
directories, which are already on `PATH`. Through the `shell` tool / terminal:

```bash
# OS packages — sudo is limited to apt-get/apt/dpkg and prompts for the agent
# user's password (SANDBOX_AGENT_PASSWORD at image build time).
sudo apt-get update && sudo apt-get install -y nano
# (`sudo apt install nano` works too; plain `apt install` without sudo fails
# with a dpkg lock permission error by design — the daemon runs as `agent`.)

# Python: pip installs to the user site out of the box in this image
# (PIP_USER=1, PIP_BREAK_SYSTEM_PACKAGES=1); venvs still recommended for isolation
pip install <package>
python3 -m venv /workspace/.venv && /workspace/.venv/bin/pip install <package>
uv pip install --system <package>        # or uv for fast project management

# Node (global prefix) and Go binaries (after installing the toolchains, below)
npm install -g <package>
go install <package>@latest
```

Sudo is restricted to the `apt-get`/`apt`/`dpkg` binaries and requires the
agent password; password caching is disabled, so every sudo call prompts.
If no password was set at build time (`SANDBOX_AGENT_PASSWORD` /
`AGENT_PASSWORD`), the account stays locked and even the apt allowlist cannot
be used. `sudo` for anything else, or with a wrong/missing password, fails.
The password is a build-time secret stored as a salted hash in `/etc/shadow`
inside the image; rotate it by rebuilding with a new value. Anyone who knows
the password and can run apt options can effectively become root *inside* the
container; the host boundary remains the container itself (loopback-only
port, named volumes, no host mounts, no Docker socket); see Security notes.
Non-interactive agent shell commands cannot answer the sudo prompt — OS
package installs through sudo are meant for a human at an interactive
terminal (or a command that explicitly supplies the password).

### Language toolchains on demand

Go, Node, and Rust are not baked into the image (that cost ~1GB). Install
any of them when needed, either through the MCP `install_toolchain` tool
(`{"name": "go"}`) or directly in a shell/terminal:

```bash
install-go        # Go 1.25 tarball -> ~/.local/go (+ wrappers in ~/go/bin)
install-node      # Node 22 tarball -> ~/.local/node (+ links in ~/.npm-global/bin)
install-rust      # rustup, minimal profile -> ~/.cargo + ~/.rustup
```

Each assumes `curl` over HTTPS works and installs only under `$HOME`:
idempotent (re-running reports the existing version), and `FORCE=1
install-go` reinstalls/upgrades. In Docker these land on the persistent
`/home/agent` volume. Bump `GO_VERSION` / `NODE_VERSION` at the top of the
scripts (in `docker/installers/`) to change the pinned versions.

### Git credentials

The image preconfigures git's `store` credential helper
(`git config --global credential.helper store`), so credentials are only
prompted **once**: the first HTTPS pull/push asks for your username and
password (for GitHub et al. use a personal access token as the password),
then git saves them in `~/.git-credentials` (mode `0600`, plaintext — anyone
with read access to that file has your credentials).

Persistence depends on how you run the container:

- **Docker Compose:** `/home/agent` is the `sandboxd-home` named volume, so
  credentials (and SSH keys/caches) survive `docker compose down`/`up`
  recreations. `docker compose down -v` deletes the volume and the credentials with it.
- **Plain `docker run`:** add `-v sandboxd-home:/home/agent` for the same
  persistence; without a volume, credentials last only until the container is removed.

To forget saved credentials: `rm ~/.git-credentials`. SSH keys are the more
secure alternative: generate a keypair in `~/.ssh`, add the public key to your
git host, and use `git@github.com:owner/repo.git` remotes.

---

## Security notes

- **Keep the port on loopback** (as in the examples) or behind your own TLS
  reverse proxy. The daemon speaks plain HTTP; anybody who can reach it with
  the key fully controls the sandbox.
- Treat `SANDBOX_API_KEY` as a root-equivalent secret for the container.
  Generate it long and random; rotate by restarting with a new value (existing
  browser sessions are invalidated).
- Least privilege: disable tool groups you don't need
  (`SANDBOX_TOOLS_SHELL_ENABLED=false`, `SANDBOX_TOOLS_CODE_ENABLED=false`, …)
  and set `allow_external_paths: false` to confine file tools to the workspace.
- Container hardening: the daemon runs as `agent` (UID 1000); the binary at
  `/usr/local/bin/sandboxd` is root-owned (0755) so the agent can't overwrite
  it with plain writes; sudo is restricted to the `apt-get`/`apt`/`dpkg`
  binaries and requires the agent password set at build time
  (`SANDBOX_AGENT_PASSWORD` for Compose, or `--build-arg AGENT_PASSWORD=…`).
  No password is baked in by default: without one the `agent` account is
  locked and sudo cannot authenticate. Sudo timestamp caching is disabled
  (`timestamp_timeout=0`), so each call asks again. Anyone who knows the
  password can still use apt options to become root *inside* the container —
  the host boundary is the container itself: loopback-only port publish,
  named volumes (no host bind mounts by default), no Docker socket, and a
  `pids_limit` in Compose. `cap_drop: [ALL]` / `no-new-privileges` are
  deliberately not used — they break the setuid sudo that apt installs need
  (verified). For stronger host
  isolation, run Docker rootless or with `userns-remap` so container root
  (reachable via sudo) is not host root.

---

## Troubleshooting

| Symptom | Fix |
|---|---|
| Daemon exits immediately, “no API keys” | Set `SANDBOX_API_KEY` (or `auth.api_keys` in YAML) — bearer mode fails fast without keys. |
| `401` from `/mcp` or APIs | Header must be `Authorization: Bearer <key>` exactly; check for stray quotes/whitespace. For the UI, log out/in again to refresh the cookie. |
| `404` on `/ui/` | The web UI is disabled — set `SANDBOX_TOOLS_WEB_UI_ENABLED=true` (default) and restart. |
| MCP call fails after initialize | You must send `Mcp-Session-Id` (from the initialize response headers) on every following request, starting with `notifications/initialized`. |
| `code_run`: “runtime not found” | Go/Node/Rust aren't baked into the image — install them with the `install_toolchain` MCP tool or `install-go`/`install-node`/`install-rust` in a shell (see *Language toolchains on demand*). Also check `tools.code.runtimes` includes the language. |
| `shell`: truncated output | Inline output is capped (50 KiB default); the full log is at the returned `log_path` under `log_dir` (`/tmp/sandboxd-logs` in Docker — ephemeral unless you mount a volume there). |
| Port already in use | Publish a different host port (`-p 127.0.0.1:18080:8080`) or stop the conflicting process. |
| Windows curl JSON errors | PowerShell mangles inline JSON — save the payload to a file and pass `--data @file.json`. |
| See what's happening | `docker logs sandboxd`; `curl http://127.0.0.1:8080/healthz` should return `ok`. |

---

## Development

```bash
make web          # cd web && npm ci && npm run build -> internal/webui/dist
make build        # web + go build -o sandboxd ./cmd/sandboxd
make test         # web + go test ./...
make docker-build # docker build -f docker/Dockerfile -t sandboxd:latest .
make docker-run   # run the image (see above; override SANDBOX_API_KEY!)
```

The Go binary embeds `internal/webui/dist` via `go:embed`. That directory is
generated and **gitignored** (never commit it). Build the web app first with
`make web` (or `cd web && npm ci && npm run build`) before running a plain
`go build`, `go test`, or `go vet`; `make build` and `make test` do this
automatically. Docker builds the UI in its `web-builder` stage, so the host
bundle is not needed for `docker build`.

Frontend dev server: `cd web && npm run dev` (the SvelteKit Vite server proxies
`/api` — including terminal WebSockets — to `http://localhost:8080`), then run
the daemon on 8080 and open the dev URL under `/ui/`. `npm run check` runs
`svelte-check` and `npm test` runs the pure helper tests. `npm run build`
cleans and regenerates `internal/webui/dist` (including the SPA fallback
`index.html` consumed by `internal/webui/embed.go`).

```text
cmd/sandboxd/            entrypoint, HTTP router, graceful shutdown
internal/config/         YAML + SANDBOX_* env config
internal/auth/           Bearer authenticator, session cookie, RequireAuth
internal/mcpserver/      MCP server + tool-group registry (/mcp)
internal/tools/files/    read/glob/grep/edit/write/patch/delete + PathGuard
internal/tools/shell/    shell/shell_output/shell_kill + job manager
internal/tools/code/     code_run
internal/terminal/       PTY session manager
internal/webui/          REST API, terminal WS, embedded UI (generated dist/, gitignored)
web/                     SvelteKit + shadcn-svelte + TypeScript frontend
docker/Dockerfile        multi-stage image (see above)
config.example.yaml      annotated example configuration
```

## License

Internal project — see repository history for provenance.
