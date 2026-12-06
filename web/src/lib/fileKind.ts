// Pure file-classification helpers for the editor pane.
//
// Classification order (see FileEditor.svelte):
//   1. Preview — media extensions, regardless of the API `binary` flag
//      (SVG is text on the wire but must preview as an image).
//   2. Edit    — API says the file is not binary.
//   3. Info    — any other binary file (metadata panel only; the blob is
//      only fetched when the user clicks Download).

export type FileKind =
  | 'edit'
  | 'preview-image'
  | 'preview-pdf'
  | 'preview-video'
  | 'info';

const IMAGE_EXTENSIONS = new Set([
  'png',
  'jpg',
  'jpeg',
  'gif',
  'webp',
  'bmp',
  'avif',
  'svg',
]);

const VIDEO_EXTENSIONS = new Set(['mp4', 'webm', 'mov', 'm4v', 'ogg']);

/** Basename of an OS-style path as returned by the API (`/` or `\` separated). */
export function baseName(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, '');
  const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  return idx >= 0 ? trimmed.slice(idx + 1) : trimmed;
}

/**
 * Lower-cased extension without the dot, or '' when there is none.
 * Dotfiles such as `.gitignore` have no extension.
 */
export function extensionOf(path: string): string {
  const name = baseName(path);
  const idx = name.lastIndexOf('.');
  if (idx <= 0) return '';
  return name.slice(idx + 1).toLowerCase();
}

export function classifyFile(path: string, binary: boolean): FileKind {
  const ext = extensionOf(path);
  if (IMAGE_EXTENSIONS.has(ext)) return 'preview-image';
  if (ext === 'pdf') return 'preview-pdf';
  if (VIDEO_EXTENSIONS.has(ext)) return 'preview-video';
  return binary ? 'info' : 'edit';
}

const LANGUAGE_BY_EXTENSION: Record<string, string> = {
  ts: 'typescript',
  // Monaco's basic-languages TypeScript grammar is registered under the
  // `typescript` id and covers .ts/.tsx; likewise `javascript` covers
  // .js/.jsx/.mjs/.cjs — there are no separate tsx/jsx language ids.
  tsx: 'typescript',
  js: 'javascript',
  jsx: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  json: 'json',
  yaml: 'yaml',
  yml: 'yaml',
  md: 'markdown',
  html: 'html',
  htm: 'html',
  css: 'css',
  scss: 'scss',
  go: 'go',
  py: 'python',
  rs: 'rust',
  sh: 'shell',
  bash: 'shell',
  c: 'c',
  h: 'c',
  cpp: 'cpp',
  cc: 'cpp',
  hpp: 'cpp',
  java: 'java',
  xml: 'xml',
  // Monaco ships no TOML grammar; the `ini` tokenizer (sections and
  // key=value pairs) is the closest built-in match for TOML files.
  toml: 'ini',
  sql: 'sql',
};

/** Monaco language id for a path, falling back to plaintext. */
export function languageForPath(path: string): string {
  const ext = extensionOf(path);
  return LANGUAGE_BY_EXTENSION[ext] ?? 'plaintext';
}

/** Human-readable byte size, e.g. `1.5 KiB`. */
export function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '—';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  const text = unit === 0 ? String(Math.round(value)) : value.toFixed(1);
  return `${text} ${units[unit]}`;
}
