// Pure helpers that turn the /api/v1/git/status payload into per-path
// decorations for the file explorer.

import type { GitStatus } from './api.js';

interface GitChangeFlags {
  staged: boolean;
  unstaged: boolean;
}

export interface GitTreeState {
  changes: Map<string, GitChangeFlags>;
  ignored: Set<string>;
  submodules: Set<string>;
}

export interface GitDecoration {
  ignored: boolean;
  submodule: boolean;
  change: 'staged' | 'unstaged' | null;
}

export const EMPTY_GIT_DECORATION: GitDecoration = {
  ignored: false,
  submodule: false,
  change: null,
};

function normalizeRelative(raw: string): string | null {
  const value = raw.replace(/\\/g, '/').replace(/^\.\//, '').replace(/\/+$/, '');
  if (!value || value === '.' || value === '..' || value.startsWith('../') || value.startsWith('/')) {
    return null;
  }
  return value;
}

function mergeChange(
  changes: Map<string, GitChangeFlags>,
  path: string,
  staged: boolean,
  unstaged: boolean,
) {
  const current = changes.get(path);
  if (current) {
    current.staged ||= staged;
    current.unstaged ||= unstaged;
  } else {
    changes.set(path, { staged, unstaged });
  }
}

/** Aggregate file changes onto every ancestor directory as well. */
export function buildGitTreeState(status: GitStatus | null | undefined): GitTreeState {
  const state: GitTreeState = {
    changes: new Map(),
    ignored: new Set(),
    submodules: new Set(),
  };
  if (!status?.is_repo) return state;

  for (const file of status.files ?? []) {
    const rel = normalizeRelative(file.path);
    if (!rel) continue;
    let cursor = rel;
    for (;;) {
      mergeChange(state.changes, cursor, !!file.staged, !!file.unstaged);
      const slash = cursor.lastIndexOf('/');
      if (slash < 0) break;
      cursor = cursor.slice(0, slash);
    }
  }
  for (const raw of status.ignored ?? []) {
    const rel = normalizeRelative(raw);
    if (rel) state.ignored.add(rel);
  }
  for (const raw of status.submodules ?? []) {
    const rel = normalizeRelative(raw);
    if (rel) state.submodules.add(rel);
  }
  return state;
}

function isIgnoredPath(state: GitTreeState, rel: string): boolean {
  let cursor = rel;
  for (;;) {
    if (state.ignored.has(cursor)) return true;
    const slash = cursor.lastIndexOf('/');
    if (slash < 0) return false;
    cursor = cursor.slice(0, slash);
  }
}

export function gitDecorationFor(
  state: GitTreeState,
  relativePath: string | null | undefined,
): GitDecoration {
  if (!relativePath) return EMPTY_GIT_DECORATION;
  const rel = normalizeRelative(relativePath);
  if (!rel) return EMPTY_GIT_DECORATION;
  const ignored = isIgnoredPath(state, rel);
  const change = state.changes.get(rel);
  return {
    ignored,
    submodule: state.submodules.has(rel),
    change: ignored ? null : change?.unstaged ? 'unstaged' : change?.staged ? 'staged' : null,
  };
}
