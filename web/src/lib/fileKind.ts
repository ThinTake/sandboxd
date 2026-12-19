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
  | 'preview-audio'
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

const AUDIO_EXTENSIONS = new Set(['wav', 'mp3', 'm4a', 'flac', 'opus']);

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

/** Markdown files get the optional rendered-preview tab. */
export function isMarkdownPath(path: string): boolean {
  const ext = extensionOf(path);
  return ext === 'md' || ext === 'markdown';
}

export type ArchiveKind = 'zip' | 'tar' | 'tar.gz' | 'tar.bz2';

const ARCHIVE_SUFFIXES: Array<[suffix: string, kind: ArchiveKind]> = [
  ['.tar.gz', 'tar.gz'],
  ['.tar.bz2', 'tar.bz2'],
  ['.tgz', 'tar.gz'],
  ['.tbz2', 'tar.bz2'],
  ['.tar', 'tar'],
  ['.zip', 'zip'],
];

/** Archive format recognized by the extract action, or null for other files. */
export function archiveKind(path: string): ArchiveKind | null {
  const name = baseName(path).toLowerCase();
  for (const [suffix, kind] of ARCHIVE_SUFFIXES) {
    if (name.endsWith(suffix)) return kind;
  }
  return null;
}

export function classifyFile(path: string, binary: boolean): FileKind {
  const ext = extensionOf(path);
  if (IMAGE_EXTENSIONS.has(ext)) return 'preview-image';
  if (ext === 'pdf') return 'preview-pdf';
  if (VIDEO_EXTENSIONS.has(ext)) return 'preview-video';
  if (AUDIO_EXTENSIONS.has(ext)) return 'preview-audio';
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

const MIME_BY_EXTENSION: Record<string, string> = {
  pdf: 'application/pdf',
  svg: 'image/svg+xml',
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  bmp: 'image/bmp',
  avif: 'image/avif',
  mp4: 'video/mp4',
  webm: 'video/webm',
  mov: 'video/quicktime',
  m4v: 'video/x-m4v',
  ogg: 'video/ogg',
  wav: 'audio/wav',
  mp3: 'audio/mpeg',
  m4a: 'audio/mp4',
  flac: 'audio/flac',
  opus: 'audio/opus',
};

/**
 * MIME type for a preview path, by extension. The server's download
 * endpoint always sends `application/octet-stream`, which makes browsers
 * download PDFs instead of rendering them and may refuse SVGs — preview
 * blobs are re-wrapped with this type in FileEditor.svelte. Unknown
 * extensions fall back to `application/octet-stream`.
 */
export function mimeForPath(path: string): string {
  return MIME_BY_EXTENSION[extensionOf(path)] ?? 'application/octet-stream';
}

export type InitialLoadPlan = 'preview' | 'read' | 'info-on-413';

/**
 * How FileEditor should initially load a path. Preview extensions
 * (image/PDF/video/audio, including SVG) go straight to the typed-blob preview
 * download and never touch the capped `readFile` endpoint, so media
 * larger than the 10 MiB inline cap still previews. Everything else is
 * read first; if that read fails with HTTP 413 (file too large),
 * `readStatus === 413` yields the info-tab fallback plan instead of an
 * error tab.
 */
export function initialLoadPlan(path: string, readStatus?: number | null): InitialLoadPlan {
  if (classifyFile(path, false).startsWith('preview-')) return 'preview';
  if (readStatus === 413) return 'info-on-413';
  return 'read';
}

/** Strip trailing path separators (keeping a lone root separator intact). */
function stripTrailingSeparators(path: string): string {
  if (path.length <= 1) return path;
  return path.replace(/[\\/]+$/, '');
}

/** True when `path` lies strictly inside directory `dir`. */
export function isPathUnderDir(path: string, dir: string): boolean {
  const base = stripTrailingSeparators(dir);
  return path.startsWith(`${base}/`) || path.startsWith(`${base}\\`);
}

export function relativePath(path: string, root: string): string | null {
  const base = stripTrailingSeparators(root);
  if (!base || !isPathUnderDir(path, base)) return null;
  return path.slice(base.length + 1);
}

/**
 * The path `path` maps to after `from` is renamed to `to` (exact match or
 * directory-prefix rename), or null when `path` is unaffected. A sibling
 * sharing a string prefix (e.g. `/w/foobar` for `/w/foo`) does not match.
 */
export function retargetPathOnRename(path: string, from: string, to: string): string | null {
  const base = stripTrailingSeparators(from);
  if (path === base) return to;
  if (isPathUnderDir(path, base)) return to + path.slice(base.length);
  return null;
}

export interface ExpandableTreeNode {
  path: string;
  expanded?: boolean;
  children?: readonly ExpandableTreeNode[];
}

/**
 * Paths of every expanded node in a tree, in preorder (parents before
 * children, so re-expanding in this order finds each node once its parent
 * is loaded again). Used by FileManager to preserve expansion state by
 * path across a directory reload.
 */
export function collectExpandedPaths(nodes: readonly ExpandableTreeNode[]): string[] {
  const out: string[] = [];
  const walk = (ns: readonly ExpandableTreeNode[]) => {
    for (const n of ns) {
      if (n.expanded) out.push(n.path);
      if (n.children) walk(n.children);
    }
  };
  walk(nodes);
  return out;
}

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
