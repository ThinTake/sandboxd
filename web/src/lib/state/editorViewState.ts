// Per-tab Monaco view state (cursor, selection, scroll, folds) kept outside
// component instances: Horizon unmounts a tab's view when another tab becomes
// active, and a component-local map would lose the state on every switch.
import type * as Monaco from 'monaco-editor/editor/editor.api';

type EditorViewState = Monaco.editor.ICodeEditorViewState | null;

const viewStates = new Map<string, EditorViewState>();

export function getEditorViewState(viewId: string): EditorViewState {
  return viewStates.get(viewId) ?? null;
}

export function setEditorViewState(viewId: string, state: EditorViewState): void {
  viewStates.set(viewId, state);
}

export function clearEditorViewState(viewId: string): void {
  viewStates.delete(viewId);
}

export function clearAllEditorViewStates(): void {
  viewStates.clear();
}
