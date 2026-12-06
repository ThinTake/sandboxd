# Implementation Plan: `sandboxd` — Dockerized MCP AI Agent Sandbox

## 1. Objective & Tech Stack
Build `sandboxd`, a single-binary Go daemon running inside a Docker container that provides an isolated computer environment for AI agents via the Model Context Protocol (MCP), paired with an embedded Svelte web UI (file manager + multi-tab terminal) for human inspection and intervention.

* **Backend:** Go 1.24+
* **MCP SDK:** `github.com/modelcontextprotocol/go-sdk/mcp` (Streamable HTTP transport)
* **WebSockets:** `github.com/coder/websocket`
* **PTY Management:** `github.com/creack/pty`
* **Config:** `gopkg.in/yaml.v3` + environment variable overrides (`SANDBOX_*`)
* **Frontend:** Svelte 5 + Vite + TypeScript + `@xterm/xterm` + `@xterm/addon-fit`, compiled to static assets and embedded into the Go binary via `//go:embed`.
* **Auth (v1):** Bearer API key authentication (`Authorization: Bearer <token>`) shared across MCP and Web UI. Keep auth behind a Go interface so OAuth 2.1 can be added later.
* **Out of Scope:** Browser automation tools (explicitly excluded).

---

## 2. Repository Structure
```text
sandboxd/
├── cmd/sandboxd/
│   └── main.go                    # Entrypoint, HTTP server, graceful shutdown
├── internal/
│   ├── config/
│   │   └── config.go              # YAML + env config loader & validation
│   ├── auth/
│   │   └── auth.go                # Authenticator interface, Bearer middleware, UI cookie exchange
│   ├── mcpserver/
│   │   ├── server.go              # MCP server wiring + StreamableHTTPHandler
│   │   └── registry.go            # ToolGroup interface & conditional registration
│   ├── tools/
│   │   ├── files/                 # read, glob, grep, edit, write, patch, delete
│   │   │   ├── group.go
│   │   │   ├── read.go
│   │   │   ├── glob.go
│   │   │   ├── grep.go
│   │   │   ├── edit.go
│   │   │   ├── write.go
│   │   │   ├── patch.go
│   │   │   ├── delete.go
│   │   │   └── pathguard.go       # Path normalization & workspace boundary checks
│   │   ├── shell/                 # shell, shell_output, shell_kill + job manager
│   │   │   ├── group.go
│   │   │   ├── manager.go
│   │   │   └── tools.go
│   │   └── code/                  # code_run (python, node, go, rust, bash)
│   │       ├── group.go
│   │       └── runner.go
│   ├── terminal/
│   │   └── manager.go             # Persistent multi-tab PTY session manager
│   └── webui/
│       ├── embed.go               # //go:embed dist/*
│       ├── files_api.go           # REST endpoints for web file manager
│       └── terminal_ws.go         # coder/websocket handler for multi-tab xterm.js
├── web/                           # Svelte 5 + Vite + TS frontend
│   ├── package.json
│   ├── vite.config.ts
│   └── src/
│       ├── App.svelte
│       ├── lib/api.ts             # Auth-aware fetch & WS helpers
│       └── components/
│           ├── AuthGate.svelte
│           ├── FileManager.svelte
│           ├── FileEditor.svelte
│           └── TerminalTabs.svelte
├── docker/
│   ├── Dockerfile
│   └── sudoers-agent
├── config.example.yaml
├── Makefile
└── go.mod

```

---

## 3. Global Configuration Schema (`config.yaml` + `SANDBOX_*` Env Overrides)

```yaml
server:
  listen: ":8080"
  workspace_dir: "/workspace"
  log_dir: "/tmp/sandboxd-logs"

auth:
  mode: "bearer"                   # "bearer" | "none" (dev only)
  api_keys: []                     # Also populated via SANDBOX_API_KEY (comma-separated)

tools:
  files:
    enabled: true                  # SANDBOX_TOOLS_FILES_ENABLED
    allow_external_paths: true     # Allow access outside workspace_dir (default true inside container)
  shell:
    enabled: true                  # SANDBOX_TOOLS_SHELL_ENABLED
    shell_bin: "/bin/bash"
    default_timeout_ms: 120000     # 2 minutes
    max_output_bytes: 51200        # 50 KiB inline cap; full output saved to log_dir
  code:
    enabled: true                  # SANDBOX_TOOLS_CODE_ENABLED
    default_timeout_ms: 60000
    runtimes: ["python3", "node", "go", "rust", "bash"]
  web_ui:
    enabled: true                  # SANDBOX_TOOLS_WEB_UI_ENABLED
    max_terminal_tabs: 10

```

---

## Phase 0: Project Scaffolding, Config & Bearer Auth

### Tasks

1. Initialize `go.mod` (`module github.com/yourorg/sandboxd`), add dependencies:
* `github.com/modelcontextprotocol/go-sdk`
* `github.com/coder/websocket`
* `github.com/creack/pty`
* `gopkg.in/yaml.v3`


2. Implement `internal/config/config.go`:
* Load defaults -> YAML file (path from `SANDBOX_CONFIG` or `/etc/sandboxd/config.yaml` if present) -> environment variable overrides.
* Fail fast at startup if `auth.mode == "bearer"` and no API keys are configured.


3. Implement `internal/auth/auth.go`:
* Define `type Authenticator interface { Authenticate(r *http.Request) error }`.
* Implement `BearerAuthenticator`:
* Validate `Authorization: Bearer <token>` using `crypto/subtle.ConstantTimeCompare` against SHA-256 hashes of configured keys.
* For Web UI & WebSocket convenience, also accept a signed/HMAC-verified `HttpOnly; SameSite=Strict` cookie (`sandboxd_session`) minted by `POST /api/v1/auth/login` when given a valid Bearer token.
* Provide `POST /api/v1/auth/logout` to clear the cookie and `GET /api/v1/auth/status` to check session validity.


* Implement HTTP middleware `RequireAuth(auth Authenticator, next http.Handler) http.Handler` returning `401 Unauthorized` on failure.


4. Set up `cmd/sandboxd/main.go` with `http.ServeMux`, unauthenticated `GET /healthz`, and graceful `SIGINT`/`SIGTERM` shutdown.

### Acceptance Criteria

* `GET /healthz` returns `200 OK` without auth.
* Protected routes return `401` without a valid Bearer token or session cookie, and `200` with one.
* Unit tests cover config env overrides and constant-time key verification.

---

## Phase 1: MCP Server Core & Modular Tool Group Registry

### Tasks

1. Implement `internal/mcpserver/registry.go`:
```go
type ToolGroup interface {
    Name() string
    Register(s *mcp.Server) error
    Shutdown(ctx context.Context) error
}

```


2. Implement `internal/mcpserver/server.go`:
* Instantiate `mcp.NewServer(&mcp.Implementation{Name: "sandboxd", Version: "0.1.0"}, nil)`.
* Iterate over configured `ToolGroup`s; **only call `Register(s)` when the group's `enabled` flag is `true**`. Disabled groups must not appear in `tools/list`.
* Mount `mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)` at `/mcp` wrapped in `RequireAuth`.



### Acceptance Criteria

* Toggling `SANDBOX_TOOLS_CODE_ENABLED=false` completely removes `code_run` from MCP `tools/list`.
* MCP client can initialize and call a dummy/health tool over `POST /mcp` with `Authorization: Bearer <key>`.

---

## Phase 2: `files` Tool Group (OpenCode-Aligned Specs)

Implement `internal/tools/files` with path normalization (`pathguard.go`): resolve relative paths against `workspace_dir`; if `allow_external_paths == false`, reject paths escaping `workspace_dir` (including via symlinks).

### Tools to Register (when `tools.files.enabled == true`)

1. **`read`**
* **Params:** `path` (string, required), `offset` (int, optional, 1-based line offset), `limit` (int, optional, default 2000).
* **Directory behavior:** If `path` is a directory, return a sorted, non-recursive listing (append `/` to subdirectories, include file sizes).
* **Text file behavior:** Return numbered lines (`1: ...`). Enforce limits: max **2,000 lines** and **50 KiB** per page; truncate individual lines exceeding **2,000 characters** (append `... [truncated]`). Include pagination metadata when truncated (total lines, next offset).
* **Binary & Media behavior:** Detect MIME type via magic bytes (`http.DetectContentType` + extension check).
* For `image/png`, `image/jpeg`, `image/gif`, `image/webp`, and `application/pdf` up to **20 MiB**: return directly as MCP `ImageContent` or `EmbeddedResource`/`BlobResourceContents` (base64).
* Reject files > 20 MiB or unsupported binary formats with a clear tool error.




2. **`glob`**
* **Params:** `pattern` (string, required, supports `**`), `path` (string, optional, defaults to `workspace_dir`), `hidden` (bool, default false), `limit` (int, default 100).
* **Behavior:** Walk filesystem (or invoke `rg --files` / pure-Go doublestar matching), skip `.git` unless `hidden: true`, enforce **30-second timeout**, sort by mtime descending, cap at `limit` and indicate if results were truncated.


3. **`grep`**
* **Params:** `pattern` (string, required), `path` (string, optional, defaults to `workspace_dir`), `include` (string, optional glob e.g. `*.go`), `literal` (bool, default false), `caseSensitive` (bool, default true), `limit` (int, default 100).
* **Behavior:** Wrap `ripgrep` (`rg --json` or `--vimgrep`) with a **30-second timeout** (`--fixed-strings` when `literal: true`, `-i` when `caseSensitive: false`, `--glob` for `include`). Return `file_path`, `line_number`, and line preview (truncated at 500 chars). Fall back to pure-Go search if `rg` is missing.


4. **`edit`**
* **Params:** `path` (string, required), `oldString` (string, required), `newString` (string, required), `replaceAll` (bool, default false).
* **Behavior:** Read existing file. Count occurrences of `oldString`.
* If `0` matches: return error.
* If `> 1` matches and `replaceAll == false`: return error stating exact match count and instructing caller to provide more context or set `replaceAll: true`.
* Write atomically (temp file + rename) preserving original file permissions.




5. **`write`**
* **Params:** `path` (string, required), `content` (string, required).
* **Behavior:** Automatically create missing parent directories (`os.MkdirAll`), write content atomically, return byte count written.


6. **`patch`**
* **Params:** `patchText` (string, required).
* **Behavior:** Parse and apply multi-file patches using the structured patch format:
* `*** Begin Patch` ... `*** End Patch`
* `*** Add File: <path>`
* `*** Update File: <path>` (with optional `*** Move to: <new_path>` and `@@` context hunks)
* `*** Delete File: <path>`


* Validate all target paths and hunks **before** mutating disk (pre-flight check) so partial failures are minimized. Return a summary of added, updated, moved, and deleted files.


7. **`delete`**
* **Params:** `path` (string, required), `recursive` (bool, default false).
* **Behavior:** Delete file or directory (refuse non-empty directory unless `recursive: true`; never allow deleting `/` or `workspace_dir` itself).



### Acceptance Criteria

* Table-driven unit tests for every tool covering: 50 KiB / 2,000-line pagination, PNG/PDF inline return vs. binary rejection, `edit` ambiguity rejection, `patch` multi-file add/update/move/delete, and `grep` literal vs. regex modes.

---

## Phase 3: `shell` & `code` Tool Groups

### A. `shell` Tool Group (`internal/tools/shell`)

1. **`shell`**
* **Params:** `command` (string, required), `workdir` (string, optional, defaults to `workspace_dir`), `timeout` (int, optional, milliseconds, default `120000`), `background` (bool, default false).
* **Foreground (`background: false`):**
* Execute via `exec.CommandContext` using `config.Tools.Shell.ShellBin` (`-c <command>`) in its own process group (`SysProcAttr{Setpgid: true}`) so timeouts kill the entire process tree (`syscall.Kill(-pgid, syscall.SIGKILL)`).
* Stream combined stdout/stderr to both an in-memory ring/head-tail buffer AND a managed log file `<log_dir>/<job_id>.log`.
* If output exceeds `max_output_bytes` (50 KiB), truncate inline output and append: `\n[Output truncated. Full log saved at: <log_path>]`.
* Return `exit_code`, `stdout_stderr`, `timed_out`, `duration_ms`, and `log_path`.


* **Background (`background: true`):**
* Start command without a default timeout, register in `JobManager` with a unique `job_id`, stream stdout/stderr to `<log_dir>/<job_id>.log`.
* Return immediately with `{job_id, pid, log_path, status: "running"}`.




2. **`shell_output`** (companion tool in `shell` group)
* **Params:** `job_id` (string, required), `offset` (int, optional byte/line offset), `limit` (int, optional).
* **Behavior:** Returns job `status` (`running` | `exited`), `exit_code` (if finished), and paginated log output.


3. **`shell_kill`** (companion tool in `shell` group)
* **Params:** `job_id` (string, required), `signal` (string, optional: `"TERM"` default or `"KILL"`).
* **Behavior:** Sends signal to the job's process group (`-pgid`).


4. On `Shutdown()`, cleanly terminate all running background jobs.

### B. `code` Tool Group (`internal/tools/code`)

1. **`code_run`**
* **Params:** `language` (enum: `python` | `node` | `go` | `rust` | `bash`), `code` (string, required), `workdir` (string, optional), `timeout` (int, optional ms, default `60000`).
* **Behavior:**
* Reject languages not enabled in `config.Tools.Code.Runtimes`.
* Write snippet to an isolated temp directory (`os.MkdirTemp`), execute with the appropriate toolchain (`python3`, `node`, `go run`, `rustc && ./out`, `bash`), clean up temp artifacts via `defer os.RemoveAll`.
* Return `stdout`, `stderr`, `exit_code`, `duration_ms`.





### Acceptance Criteria

* Foreground timeout kills child processes (e.g., `sleep 60` spawned inside a subshell).
* Background job (`python3 -m http.server`) starts immediately, can be inspected via `shell_output`, and killed via `shell_kill`.
* Output > 50 KiB truncates inline and preserves full output in `<log_dir>/<job_id>.log`.

---

## Phase 4: Backend PTY Session Manager, File REST API & WebSockets

Only mounted when `tools.web_ui.enabled == true`. All `/api/v1/*` routes (except `/api/v1/auth/login` and `/api/v1/auth/status`) are wrapped in `RequireAuth`.

### 1. Multi-Tab PTY Manager (`internal/terminal/manager.go`)

* Manage named/ID'd PTY sessions (`map[string]*Session`) protected by `sync.RWMutex`, capped at `max_terminal_tabs`.
* Each `Session` holds:
* `ID`, `Title`, `CreatedAt`, `Cwd`, `Status` (`running` | `exited`)
* `*os.File` (PTY master from `pty.StartWithSize`), `*exec.Cmd`
* Ring buffer (e.g., 64 KiB) of recent output so reconnecting/switching tabs replays recent scrollback.
* Fan-out subscriber channel map so a tab can disconnect and reconnect without killing the underlying shell.


* **REST Endpoints:**
* `GET /api/v1/terminals` — List active/exited terminal tabs.
* `POST /api/v1/terminals` — Spawn a new PTY tab (optional `title`, `cwd`), returns session metadata.
* `PATCH /api/v1/terminals/{id}` — Rename tab.
* `DELETE /api/v1/terminals/{id}` — Kill PTY process group and remove tab.



### 2. Terminal WebSocket (`internal/webui/terminal_ws.go`)

* Route: `GET /api/v1/terminals/{id}/ws`
* Use `github.com/coder/websocket`:
* Accept connection with `websocket.Accept(w, r, &websocket.AcceptOptions{...})`.
* Replay scrollback buffer on connect.
* **Protocol:**
* `websocket.MessageBinary`: Raw terminal stdin (client -> server) and stdout (server -> client).
* `websocket.MessageText`: JSON control frames:
* Client -> Server: `{"type":"resize","cols":120,"rows":40}` -> calls `pty.Setsize`.
* Server -> Client: `{"type":"exit","code":0}`.




* Leverage `coder/websocket`'s safe concurrent writes and `context.Context` cancellation for clean teardown when the tab closes or server shuts down.



### 3. File Manager REST API (`internal/webui/files_api.go`)

* Reuse `pathguard.go` from Phase 2.
* Endpoints:
* `GET /api/v1/files?path=...` — List directory entries (name, is_dir, size, mod_time, permissions).
* `GET /api/v1/files/content?path=...` — Read file content (with binary flag / download mode `?download=1`).
* `PUT /api/v1/files/content?path=...` — Save edited text file.
* `POST /api/v1/files/mkdir` — Create directory.
* `POST /api/v1/files/upload?path=...` — Multipart file upload.
* `POST /api/v1/files/rename` — Move/rename file or directory.
* `DELETE /api/v1/files?path=...&recursive=true` — Delete file or directory.



### Acceptance Criteria

* Opening 3 terminal sessions via REST + WebSocket runs 3 independent bash shells; closing a WebSocket and reconnecting replays scrollback and keeps the shell alive.
* Resizing a WebSocket client updates `tput cols` / `tput lines` inside the PTY.

---

## Phase 5: Svelte 5 Web UI & `go:embed` Integration

### Tasks

1. Scaffold `web/` using Vite + Svelte 5 + TypeScript (`npm create vite@latest`).
* Install `@xterm/xterm` and `@xterm/addon-fit`.
* Configure `vite.config.ts` with `base: "/ui/"` and output directory `../internal/webui/dist` (plus dev proxy to `http://localhost:8080` for `/api`).


2. Build Components:
* **`AuthGate.svelte`**: On load, calls `GET /api/v1/auth/status`. If `401`, prompts for the Bearer API Key and submits to `POST /api/v1/auth/login` to set the session cookie.
* **Split-Pane Layout (`App.svelte`)**:
* Left pane: **`FileManager.svelte`** — collapsible directory tree, refresh button, new file/folder, upload, rename, delete, download.
* Right top pane: **`FileEditor.svelte`** — tabbed or single-file viewer/editor with monospace code editing, dirty indicator, `Ctrl+S` save, and image/PDF preview.
* Right bottom pane (resizable): **`TerminalTabs.svelte`**:
* Tab bar displaying all sessions from `GET /api/v1/terminals`, `+` button to spawn a new tab, double-click to rename, `×` to kill/close.
* Mounts an `@xterm/xterm` + `FitAddon` instance per active tab connected to `ws(s)://<host>/api/v1/terminals/{id}/ws`.
* Uses `ResizeObserver` to send `{"type":"resize","cols":...,"rows":...}` frames automatically.






3. Embed & Serve (`internal/webui/embed.go`):
* `//go:embed all:dist`
* Serve `/ui/*` via `http.FileServerFS` with SPA fallback to `index.html`. Redirect `/` to `/ui/` when `web_ui` is enabled.



### Acceptance Criteria

* `npm run build` outputs directly into `internal/webui/dist` and `go build ./cmd/sandboxd` produces a single self-contained binary with zero external runtime asset dependencies.
* User can log in with API key, browse/edit/save files, open multiple terminal tabs, run `htop` or `vim` in one tab and `ls` in another, switch tabs, and refresh the page without losing terminal sessions.

---

## Phase 6: Docker Image, Dynamic Package Installs & Verification

### Tasks

1. Create `docker/Dockerfile` (multi-stage build):
* **Stage 1 (`web-builder`):** `node:22-slim` -> `npm ci && npm run build`.
* **Stage 2 (`go-builder`):** `golang:1.24-bookworm` -> copies `web` dist -> `CGO_ENABLED=0 go build -o /out/sandboxd ./cmd/sandboxd`.
* **Stage 3 (`runtime`):** `debian:bookworm-slim`
* Install base tools: `tini`, `bash`, `ca-certificates`, `curl`, `git`, `ripgrep`, `sudo`, `build-essential`, `python3`, `python3-venv`, `nodejs`, `npm`, `golang-go` (or install `uv` + `node` cleanly).
* Create non-root user `agent` (UID 1000) owning `/workspace` and `/home/agent`.
* Configure user-space package paths in `agent`'s environment (`NPM_CONFIG_PREFIX=/home/agent/.npm-global`, `PIP_USER=1`, `UV_CACHE_DIR=/home/agent/.cache/uv`, `GOPATH=/home/agent/go`, `CARGO_HOME=/home/agent/.cargo`, all added to `PATH`) so language package installs work without root.
* Copy `docker/sudoers-agent` to `/etc/sudoers.d/agent` (`chmod 0440`):
```text
agent ALL=(root) NOPASSWD: /usr/bin/apt-get, /usr/bin/dpkg

```


This enables the agent to install OS packages via `sudo apt-get update && sudo apt-get install -y <pkg>` through the normal `shell` tool without unrestricted root.
* Copy `/out/sandboxd` to `/usr/local/bin/sandboxd` (owned by `root:root`, mode `0755`, so the agent cannot overwrite or tamper with the daemon binary).
* Set `USER agent`, `WORKDIR /workspace`, `EXPOSE 8080`, `ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/sandboxd"]`.




2. Create `Makefile` targets: `web`, `build`, `test`, `docker-build`, `docker-run`.
3. Run end-to-end verification against the running container:
* Verify `tools/list` reflects `SANDBOX_TOOLS_*_ENABLED` toggles.
* Verify `files` tools (`write` -> `read` -> `edit` -> `grep` -> `glob` -> `patch` -> `delete`).
* Verify `shell` foreground, background, and `sudo apt-get update && sudo apt-get install -y jq` followed by `jq --version`.
* Verify `code_run` across Python, Node, and Bash.
* Verify Web UI auth gate, file manager CRUD, and multi-tab terminal creation/switching/resize.
