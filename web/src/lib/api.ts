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
  expires_at?: string;
  error?: string;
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
export function logout(): Promise<{ authenticated: boolean }> {
  return request('/api/v1/auth/logout', { method: 'POST' });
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
  if (!resp.ok) throw new ApiError(await errorMessage(resp), resp.status);
  return resp.blob();
}

/** PUT /api/v1/files/content?path=... with a raw text body. */
export function writeFile(path: string, content: string): Promise<unknown> {
  return request(`/api/v1/files/content?path=${encodeURIComponent(path)}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'text/plain; charset=utf-8' },
    body: content,
  });
}

export function mkdir(path: string): Promise<unknown> {
  return request('/api/v1/files/mkdir', jsonInit('POST', { path }));
}

/** POST /api/v1/files/upload?path=<dir> as multipart/form-data. */
export function uploadFiles(dir: string, files: File[]): Promise<unknown> {
  const form = new FormData();
  for (const file of files) {
    form.append('file', file, file.name);
  }
  return request(`/api/v1/files/upload?path=${encodeURIComponent(dir)}`, {
    method: 'POST',
    body: form,
  });
}

export function renameFile(from: string, to: string): Promise<unknown> {
  return request('/api/v1/files/rename', jsonInit('POST', { from, to }));
}

export function deleteFile(path: string, recursive = false): Promise<unknown> {
  const q = `?path=${encodeURIComponent(path)}${recursive ? '&recursive=true' : ''}`;
  return request(`/api/v1/files${q}`, { method: 'DELETE' });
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

/** Join a directory path (OS-style, as returned by the API) with a name. */
export function joinPath(dir: string, name: string): string {
  if (dir.endsWith('/') || dir.endsWith('\\')) return dir + name;
  return `${dir}/${name}`;
}

/** Parent directory of an OS-style path returned by the API. */
export function parentPath(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, '');
  const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  if (idx < 0) return '.';
  if (idx === 0) return trimmed.slice(0, 1);
  return trimmed.slice(0, idx);
}
