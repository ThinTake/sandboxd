import type { LayoutConfig } from 'horizon-layout';
import type { UiSnapshot } from './ui.svelte';

export const STORAGE_KEY = 'sandboxd.workbench.v1';

export interface PersistedDoc {
  id: string;
  path: string;
}

export interface PersistedView {
  id: string;
  docId: string;
  /** Render this view as a rendered Markdown preview instead of the editor. */
  preview?: boolean;
  /** Unpinned single-click preview tab, replaceable by the next single-click open. */
  temporary?: boolean;
}

export interface PersistedWorkspace {
  version: 1;
  layout: LayoutConfig;
  docs: PersistedDoc[];
  views: PersistedView[];
  activeViewId: string | null;
  terminalOrder: string[];
  activeTerminalId: string | null;
  ui: UiSnapshot;
}

export function loadPersisted(): PersistedWorkspace | null {
  if (typeof localStorage === 'undefined') return null;
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<PersistedWorkspace>;
    if (!parsed || parsed.version !== 1) return null;
    return {
      version: 1,
      layout: (parsed.layout ?? {}) as LayoutConfig,
      docs: Array.isArray(parsed.docs) ? parsed.docs : [],
      views: Array.isArray(parsed.views) ? parsed.views : [],
      activeViewId: typeof parsed.activeViewId === 'string' ? parsed.activeViewId : null,
      terminalOrder: Array.isArray(parsed.terminalOrder) ? parsed.terminalOrder : [],
      activeTerminalId:
        typeof parsed.activeTerminalId === 'string' ? parsed.activeTerminalId : null,
      ui: (parsed.ui ?? {}) as UiSnapshot,
    };
  } catch {
    return null;
  }
}

export function savePersisted(data: PersistedWorkspace) {
  if (typeof localStorage === 'undefined') return;
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(data));
  } catch {
    // Quota/unavailable storage is non-fatal: the workbench keeps running.
  }
}

export function clearPersisted() {
  if (typeof localStorage === 'undefined') return;
  try {
    localStorage.removeItem(STORAGE_KEY);
  } catch {
    // ignore
  }
}
