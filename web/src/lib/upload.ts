// Pure helpers for the upload queue and drag-and-drop in FileManager.

export interface DropTarget {
  path: string;
  isDir: boolean;
}

/**
 * Upload completion percentage, rounded and clamped to 0..100.
 * An unknown or non-positive total (empty file, length not computable)
 * reports 0 so the UI can show an indeterminate bar instead.
 */
export function uploadPercent(loaded: number, total: number): number {
  if (!Number.isFinite(loaded) || !Number.isFinite(total) || total <= 0) return 0;
  const percent = (loaded / total) * 100;
  if (percent <= 0) return 0;
  if (percent >= 100) return 100;
  return Math.round(percent);
}

/** Parent directory of an OS-style path (mirrors api.parentPath). */
function parentDir(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, '');
  const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  if (idx < 0) return '.';
  if (idx === 0) return trimmed.slice(0, 1);
  return trimmed.slice(0, idx);
}

/**
 * Directory an upload dropped on `target` should go to: the folder itself
 * for folder rows, the file's parent for file rows, and the currently open
 * directory when the drop was not over a row.
 */
export function resolveDropDir(target: DropTarget | null, currentDir: string): string {
  if (!target) return currentDir;
  return target.isDir ? target.path : parentDir(target.path);
}

/**
 * Join a directory with a relative folder name from a dropped directory
 * entry, matching the directory's separator style.
 */
export function joinDropPath(dir: string, name: string): string {
  const sep = dir.includes('\\') ? '\\' : '/';
  const base = dir.replace(/[\\/]+$/, '');
  if (base === '') return `${sep}${name}`;
  return `${base}${sep}${name}`;
}
