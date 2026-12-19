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
  /** Pinned tab anchored at the start of its group and kept by bulk close actions. */
  pinned?: boolean;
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

/** Validate and normalize a workspace snapshot loaded from the server. */
export function normalizePersisted(raw: unknown): PersistedWorkspace | null {
  if (!raw || typeof raw !== 'object') return null;
  const parsed = raw as Partial<PersistedWorkspace>;
  if (parsed.version !== 1) return null;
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
}

/** Remove the legacy browser-local workspace snapshot. */
export function clearPersisted() {
  if (typeof localStorage === 'undefined') return;
  try {
    localStorage.removeItem(STORAGE_KEY);
  } catch {
    // ignore
  }
}
