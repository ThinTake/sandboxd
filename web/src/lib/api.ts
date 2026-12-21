// Auth-aware fetch helpers matching the Phase 4 REST/WS contracts in
// internal/webui (see files_api.go, terminals_api.go, terminal_ws.go) and
// the auth handlers in internal/auth/auth.go.
//
// All requests are same-origin with credentials so the sandboxd_session
// cookie (minted by POST /api/v1/auth/login) is sent automatically,
// including to the terminal WebSocket handshake (browsers cannot set
// Authorization headers there).

export interface AuthStatus {
  authenticated: boolean;
  method?: string;
  mode?: string;
  login_url?: string;
  expires_at?: string;
  error?: string;
}

export interface LogoutResult {
  authenticated: boolean;
  redirect_url?: string;
}

export interface FileEntry {
  name: string;
  path: string;
  is_dir: boolean;
  is_symlink: boolean;
  size: number;
  mod_time: string;
  permissions: string;
}

export interface FileList {
  path: string;
  entries: FileEntry[];
}

export interface FileContent {
  path: string;
  size: number;
  mod_time: string;
  permissions: string;
  binary: boolean;
  content: string;
}

export interface TerminalInfo {
  id: string;
  title: string;
  created_at: string;
  cwd: string;
  status: 'running' | 'exited' | string;
  exit_code?: number;
  cols: number;
  rows: number;
}

export class ApiError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

// Called for 401 responses on protected endpoints so the shell can send the
// user back to login without clearing in-memory editor work. Auth endpoints
// (login/status/logout) are excluded: a wrong API key is a form error.
let unauthorizedHandler: (() => void) | null = null;
let unauthorizedNotified = false;

export function setUnauthorizedHandler(handler: (() => void) | null) {
  unauthorizedHandler = handler;
  unauthorizedNotified = false;
}

export function resetUnauthorizedNotification() {
  unauthorizedNotified = false;
}

function notifyUnauthorized(path: string) {
  if (path.startsWith('/api/v1/auth/')) return;
  if (unauthorizedNotified) return;
  unauthorizedNotified = true;
  unauthorizedHandler?.();
}

async function errorMessage(resp: Response): Promise<string> {
  try {
    const body = (await resp.clone().json()) as { error?: string };
    if (body.error) return body.error;
  } catch {
    // fall through to the generic message
  }
  return `Request failed (${resp.status} ${resp.statusText})`;
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const resp = await fetch(path, { credentials: 'same-origin', ...init });
  if (!resp.ok) {
    if (resp.status === 401) notifyUnauthorized(path);
    throw new ApiError(await errorMessage(resp), resp.status);
  }
  if (resp.status === 204) {
    return undefined as T;
  }
  return (await resp.json()) as T;
}

function jsonInit(method: string, payload: unknown): RequestInit {
  return {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  };
}

// --- Auth -----------------------------------------------------------------

/** GET /api/v1/auth/status — 401 means "not logged in", not an error. */
export async function getAuthStatus(): Promise<AuthStatus> {
  const resp = await fetch('/api/v1/auth/status', { credentials: 'same-origin' });
  const body = (await resp.json().catch(() => ({ authenticated: false }))) as AuthStatus;
  return { ...body, authenticated: resp.ok && body.authenticated === true };
}

/** POST /api/v1/auth/login with {"api_key": "..."}; sets the session cookie. */
export function login(apiKey: string): Promise<AuthStatus> {
  return request<AuthStatus>('/api/v1/auth/login', jsonInit('POST', { api_key: apiKey }));
}

/** POST /api/v1/auth/logout — clears the session cookie. */
export function logout(): Promise<LogoutResult> {
  return request<LogoutResult>('/api/v1/auth/logout', { method: 'POST' });
}

// --- Files ----------------------------------------------------------------

export function listFiles(path: string): Promise<FileList> {
  return request<FileList>(`/api/v1/files?path=${encodeURIComponent(path)}`);
}

export function readFile(path: string): Promise<FileContent> {
  return request<FileContent>(`/api/v1/files/content?path=${encodeURIComponent(path)}`);
}

/** GET /api/v1/files/content?path=...&download=1 as a Blob (cookie-authed). */
export async function downloadFile(path: string): Promise<Blob> {
  const resp = await fetch(
    `/api/v1/files/content?path=${encodeURIComponent(path)}&download=1`,
    { credentials: 'same-origin' },
  );
  if (!resp.ok) {
    if (resp.status === 401) notifyUnauthorized('/api/v1/files/content');
    throw new ApiError(await errorMessage(resp), resp.status);
  }
  return resp.blob();
}

export interface FileWriteResult {
  path: string;
  size: number;
  is_dir: boolean;
  mod_time: string;
  permissions: string;
}

/** PUT /api/v1/files/content?path=... with a raw text body. */
export function writeFile(path: string, content: string): Promise<FileWriteResult> {
  return request<FileWriteResult>(`/api/v1/files/content?path=${encodeURIComponent(path)}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'text/plain; charset=utf-8' },
    body: content,
  });
}

export function mkdir(path: string): Promise<unknown> {
  return request('/api/v1/files/mkdir', jsonInit('POST', { path }));
}

export interface UploadProgressOptions {
  onProgress?: (loaded: number, total: number) => void;
  signal?: AbortSignal;
}

/**
 * POST /api/v1/files/upload?path=<dir> for a single file, via
 * XMLHttpRequest so upload progress is observable (fetch has no reliable
 * upload-progress event). Aborts via `signal`; non-2xx responses reject
 * with the server's JSON `error` message in an ApiError (status kept).
 */
export function uploadFileWithProgress(
  dir: string,
  file: File,
  opts: UploadProgressOptions = {},
): Promise<unknown> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('POST', `/api/v1/files/upload?path=${encodeURIComponent(dir)}`);
    xhr.withCredentials = true;

    const signal = opts.signal;
    const onAbort = () => xhr.abort();
    const cleanup = () => signal?.removeEventListener('abort', onAbort);
    if (signal) {
      if (signal.aborted) {
        reject(new DOMException('Upload cancelled', 'AbortError'));
        return;
      }
      signal.addEventListener('abort', onAbort, { once: true });
    }

    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable) opts.onProgress?.(event.loaded, event.total);
    };
    xhr.onload = () => {
      cleanup();
      let body: unknown;
      try {
        body = xhr.responseText ? JSON.parse(xhr.responseText) : undefined;
      } catch {
        body = undefined;
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(body);
        return;
      }
      const message =
        (body as { error?: string } | undefined)?.error ??
        `Request failed (${xhr.status} ${xhr.statusText})`;
      if (xhr.status === 401) notifyUnauthorized('/api/v1/files/upload');
      reject(new ApiError(message, xhr.status));
    };
    xhr.onerror = () => {
      cleanup();
      reject(new ApiError('Network error during upload', 0));
    };
    xhr.onabort = () => {
      cleanup();
      reject(new DOMException('Upload cancelled', 'AbortError'));
    };

    const form = new FormData();
    form.append('file', file, file.name);
    xhr.send(form);
  });
}

/**
 * Upload several files to one directory, one request at a time, reusing
 * the progress-capable single-file primitive. Returns each response body.
 */
export async function uploadFiles(dir: string, files: File[]): Promise<unknown[]> {
  const results: unknown[] = [];
  for (const file of files) {
    results.push(await uploadFileWithProgress(dir, file));
  }
  return results;
}

export function copyFile(from: string, to: string, overwrite = false): Promise<unknown> {
  const q = overwrite ? '?overwrite=true' : '';
  return request(`/api/v1/files/copy${q}`, jsonInit('POST', { from, to }));
}

export function renameFile(from: string, to: string): Promise<unknown> {
  return request('/api/v1/files/rename', jsonInit('POST', { from, to }));
}

export function deleteFile(path: string, recursive = false): Promise<unknown> {
  const q = `?path=${encodeURIComponent(path)}${recursive ? '&recursive=true' : ''}`;
  return request(`/api/v1/files${q}`, { method: 'DELETE' });
}

export interface ArchiveResult {
  path: string;
}

/** POST /api/v1/files/compress - create a sibling ZIP archive of a file/folder. */
export function compressPath(path: string): Promise<ArchiveResult> {
  return request<ArchiveResult>('/api/v1/files/compress', jsonInit('POST', { path }));
}

/** POST /api/v1/files/extract - extract an archive into a sibling folder. */
export function extractArchive(path: string): Promise<ArchiveResult> {
  return request<ArchiveResult>('/api/v1/files/extract', jsonInit('POST', { path }));
}

// --- Git ------------------------------------------------------------------

export interface GitFileStatus {
  path: string;
  orig_path?: string;
  index_status: string;
  worktree_status: string;
  staged: boolean;
  unstaged: boolean;
  conflict?: boolean;
}

export interface GitStatus {
  is_repo: boolean;
  branch: string;
  oid: string;
  upstream: string;
  ahead: number;
  behind: number;
  files: GitFileStatus[];
  ignored: string[];
  submodules: string[];
}

export interface GitDiff {
  path: string;
  orig_path?: string;
  staged: boolean;
  commit?: string;
  binary: boolean;
  original: string;
  modified: string;
}

export interface GitCommitSummary {
  oid: string;
  short_oid: string;
  subject: string;
  author_name: string;
  author_email: string;
  author_date: string;
}

export interface GitCommitList {
  commits: GitCommitSummary[];
  has_more: boolean;
}

export interface GitCommitChange {
  path: string;
  orig_path?: string;
  status: string;
}

export interface GitCommitDetail {
  oid: string;
  files: GitCommitChange[];
}

export interface GitOutput {
  output: string;
}

export function getGitStatus(): Promise<GitStatus> {
  return request<GitStatus>('/api/v1/git/status');
}

export function getGitCommits(skip = 0, limit = 20): Promise<GitCommitList> {
  return request<GitCommitList>(`/api/v1/git/commits?skip=${skip}&limit=${limit}`);
}

export function getGitCommit(oid: string): Promise<GitCommitDetail> {
  return request<GitCommitDetail>(`/api/v1/git/commits/${encodeURIComponent(oid)}`);
}

export function getGitDiff(path: string, staged: boolean, origPath = '', commit = ''): Promise<GitDiff> {
  let url = `/api/v1/git/diff?path=${encodeURIComponent(path)}`;
  if (staged) url += '&staged=1';
  if (origPath) url += `&orig_path=${encodeURIComponent(origPath)}`;
  if (commit) url += `&commit=${encodeURIComponent(commit)}`;
  return request<GitDiff>(url);
}

export function stageGitPaths(paths: string[]): Promise<unknown> {
  return request('/api/v1/git/stage', jsonInit('POST', { paths }));
}

export function unstageGitPaths(paths: string[]): Promise<unknown> {
  return request('/api/v1/git/unstage', jsonInit('POST', { paths }));
}

export function discardGitPaths(paths: string[]): Promise<unknown> {
  return request('/api/v1/git/discard', jsonInit('POST', { paths }));
}

export function commitGit(message: string): Promise<GitOutput> {
  return request<GitOutput>('/api/v1/git/commit', jsonInit('POST', { message }));
}

export function pullGit(): Promise<GitOutput> {
  return request<GitOutput>('/api/v1/git/pull', { method: 'POST' });
}

export function pushGit(): Promise<GitOutput> {
  return request<GitOutput>('/api/v1/git/push', { method: 'POST' });
}

// --- Terminals ------------------------------------------------------------

export async function listTerminals(): Promise<TerminalInfo[]> {
  const resp = await request<{ terminals: TerminalInfo[] }>('/api/v1/terminals');
  return resp.terminals ?? [];
}

export function createTerminal(title = '', cwd = ''): Promise<TerminalInfo> {
  return request<TerminalInfo>('/api/v1/terminals', jsonInit('POST', { title, cwd }));
}

export function renameTerminal(id: string, title: string): Promise<TerminalInfo> {
  return request<TerminalInfo>(
    `/api/v1/terminals/${encodeURIComponent(id)}`,
    jsonInit('PATCH', { title }),
  );
}

export function deleteTerminal(id: string): Promise<void> {
  return request<void>(`/api/v1/terminals/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

/** ws(s)://<host>/api/v1/terminals/{id}/ws — session cookie authenticates it. */
export function terminalWsUrl(id: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  return `${proto}//${window.location.host}/api/v1/terminals/${encodeURIComponent(id)}/ws`;
}

// --- Activity (MCP monitor) -----------------------------------------------

/** One event from GET /api/v1/activity (see internal/activity). */
export interface ActivityEvent {
  seq: number;
  id: string;
  time: string;
  kind: 'tool.started' | 'tool.completed' | 'tool.failed' | 'client.connected' | string;
  tool: string;
  client: string;
  args_summary: string;
  status: 'running' | 'succeeded' | 'failed' | '' | string;
  duration_ms: number;
  error: string;
  result_summary: string;
}

export interface ActivityList {
  events: ActivityEvent[];
  latest_seq: number;
}

/** GET /api/v1/activity?since=<seq>&limit=<n> — events after `since`, chronological. */
export function getActivity(since = 0, limit = 200): Promise<ActivityList> {
  return request<ActivityList>(`/api/v1/activity?since=${since}&limit=${limit}`);
}

/** DELETE /api/v1/activity — clears the in-memory activity feed. */
export function clearActivity(): Promise<{ cleared: boolean }> {
  return request<{ cleared: boolean }>('/api/v1/activity', { method: 'DELETE' });
}

// --- Processes --------------------------------------------------------------

export interface ProcessInfo {
  pid: number;
  ppid: number;
  uid: number;
  state: string;
  rss_kib: number;
  uptime_secs: number;
  command: string;
  /** terminal | mcp-shell | mcp | sandboxd | system — see processes_api.go. */
  source: string;
}

export interface ProcessList {
  processes: ProcessInfo[];
  /** False where the OS process table is unavailable (non-Linux dev hosts). */
  supported: boolean;
}

/** GET /api/v1/processes — snapshot of the container's process table. */
export function getProcesses(): Promise<ProcessList> {
  return request<ProcessList>('/api/v1/processes');
}

// --- Toolchain installs -----------------------------------------------------

export interface ToolchainInfo {
  name: string;
  binary: string;
  installed: boolean;
  /** True when installed by sandboxd's scripts into the agent home. */
  managed: boolean;
  path?: string;
  version?: string;
  default_version: string;
}

export interface ToolchainUninstall {
  name: string;
  status: string;
  removed: string[];
}

export interface ToolchainList {
  toolchains: ToolchainInfo[];
  installing: boolean;
}

export interface ToolchainInstall {
  name: string;
  status: 'running' | 'already_installed' | string;
  job_id?: string;
  log_path?: string;
  binary_path?: string;
}

export interface InstallJobStatus {
  running: boolean;
  exit_code: number;
  timed_out: boolean;
  tail: string;
}

/** GET /api/v1/toolchains — installed state of Go/Node/Rust. */
export function getToolchains(): Promise<ToolchainList> {
  return request<ToolchainList>('/api/v1/toolchains');
}

/**
 * POST /api/v1/toolchains/{name}/install — start an async install job.
 * A non-empty version pins that exact version (reinstalling even when a
 * toolchain is already present); empty uses the script default.
 */
export function installToolchain(name: string, version = ''): Promise<ToolchainInstall> {
  return request<ToolchainInstall>(
    `/api/v1/toolchains/${encodeURIComponent(name)}/install`,
    jsonInit('POST', version ? { version } : {}),
  );
}

/** POST /api/v1/toolchains/{name}/uninstall — remove a managed install. */
export function uninstallToolchain(name: string): Promise<ToolchainUninstall> {
  return request<ToolchainUninstall>(
    `/api/v1/toolchains/${encodeURIComponent(name)}/uninstall`,
    { method: 'POST' },
  );
}

/** GET /api/v1/toolchains/jobs/{job_id} — install progress + log tail. */
export function getInstallJob(jobId: string): Promise<InstallJobStatus> {
  return request<InstallJobStatus>(`/api/v1/toolchains/jobs/${encodeURIComponent(jobId)}`);
}

// --- Shell PATH settings ----------------------------------------------------

/**
 * Response of GET/PUT /api/v1/settings/shell-path: the extra directories
 * prepended to PATH for agent-spawned processes, the resulting effective
 * PATH, and whether saves persist across restarts.
 */
export interface ShellPathSettings {
  extra_path_dirs: string[];
  effective_path: string;
  persistent: boolean;
}

/** GET /api/v1/settings/shell-path — current agent shell PATH settings. */
export function getShellPathSettings(): Promise<ShellPathSettings> {
  return request<ShellPathSettings>('/api/v1/settings/shell-path');
}

/** PUT /api/v1/settings/shell-path with {"extra_path_dirs": [...]}. */
export function updateShellPathSettings(extraPathDirs: string[]): Promise<ShellPathSettings> {
  return request<ShellPathSettings>(
    '/api/v1/settings/shell-path',
    jsonInit('PUT', { extra_path_dirs: extraPathDirs }),
  );
}

// --- Web UI preferences ---------------------------------------------------

export type MarkdownOpenMode = 'edit' | 'preview';

/** Response of GET/PUT /api/v1/settings/preferences. */
export interface WebPreferences {
  word_wrap: boolean;
  markdown_open_mode: MarkdownOpenMode;
  persistent: boolean;
}

/** GET /api/v1/settings/preferences - persisted web UI preferences. */
export function getWebPreferences(): Promise<WebPreferences> {
  return request<WebPreferences>('/api/v1/settings/preferences');
}

/** PUT /api/v1/settings/preferences with the full preference set. */
export function updateWebPreferences(input: {
  word_wrap: boolean;
  markdown_open_mode: MarkdownOpenMode;
}): Promise<WebPreferences> {
  return request<WebPreferences>('/api/v1/settings/preferences', jsonInit('PUT', input));
}

// --- Workspace & editor state ---------------------------------------------

export interface WorkspaceInfo {
  workspace_dir: string;
  default_dir: string;
  persistent: boolean;
}

export interface WorkspaceStateResponse {
  workspace_dir: string;
  state: unknown | null;
  persistent: boolean;
}

export interface DirectoryItem {
  name: string;
  path: string;
}

export interface DirectoryShortcut {
  label: string;
  path: string;
}

export interface DirectoryListing {
  path: string;
  parent?: string;
  directories: DirectoryItem[];
  shortcuts: DirectoryShortcut[];
}

/** GET /api/v1/workspace - active web UI workspace directory. */
export function getWorkspace(): Promise<WorkspaceInfo> {
  return request<WorkspaceInfo>('/api/v1/workspace');
}

/** PUT /api/v1/workspace - switch and persist the active workspace directory. */
export function updateWorkspace(workspaceDir: string): Promise<WorkspaceInfo> {
  return request<WorkspaceInfo>('/api/v1/workspace', jsonInit('PUT', { workspace_dir: workspaceDir }));
}

/** GET /api/v1/workspace/state - saved editor snapshot for the active workspace. */
export function getWorkspaceState(): Promise<WorkspaceStateResponse> {
  return request<WorkspaceStateResponse>('/api/v1/workspace/state');
}

/** GET /api/v1/workspace/browse - list folders allowed for workspace switching. */
export function browseWorkspaceDirs(path = ''): Promise<DirectoryListing> {
  const query = path ? `?path=${encodeURIComponent(path)}` : '';
  return request<DirectoryListing>(`/api/v1/workspace/browse${query}`);
}

/** PUT /api/v1/workspace/state - save the editor snapshot for the active workspace. */
export function saveWorkspaceState(
  state: unknown,
  opts: { keepalive?: boolean } = {},
): Promise<unknown> {
  return request('/api/v1/workspace/state', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(state),
    ...(opts.keepalive ? { keepalive: true } : {}),
  });
}

/** Join a directory path (OS-style, as returned by the API) with a name. */
export function joinPath(dir: string, name: string): string {
  if (dir.endsWith('/') || dir.endsWith('\\')) return dir + name;
  // Keep the separator style of the API's directory paths (Windows paths
  // come back backslash-separated and must match FileEntry.path exactly).
  const sep = dir.includes('\\') && !dir.includes('/') ? '\\' : '/';
  return `${dir}${sep}${name}`;
}

/** Parent directory of an OS-style path returned by the API. */
export function parentPath(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, '');
  const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  if (idx < 0) return '.';
  if (idx === 0) return trimmed.slice(0, 1);
  return trimmed.slice(0, idx);
}
