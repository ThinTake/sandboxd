import { auth } from './auth.svelte.js';
import { clearPersisted } from './persistence.js';
import { preferences } from './preferences.svelte.js';
import { settings } from './settings.svelte.js';
import { terminals } from './terminals.svelte.js';
import { ui } from './ui.svelte.js';
import { workbench } from './workbench.svelte.js';
import { workspaceStore } from './workspace.svelte.js';

export function hasUnsavedWork(): boolean {
  return workbench.hasDirtyDocs() || settings.dirty;
}

/**
 * Explicit sign-out: close sockets, drop in-memory editor documents and
 * clear saved workspace state. Terminal processes are not killed; only the
 * browser's connections/controllers are disposed.
 */
export async function signOutAndReset(): Promise<void> {
  await auth.logout();
  clearPersisted();
  terminals.reset();
  workbench.reset();
  settings.reset();
  preferences.reset();
  workspaceStore.reset();
  ui.reset();
}
