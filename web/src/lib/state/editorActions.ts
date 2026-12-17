// Registry of mounted Monaco editors by tab view id so header buttons in
// FileView can open that editor's find/replace widget.
import type * as Monaco from 'monaco-editor/editor/editor.api';

const editors = new Map<string, Monaco.editor.IStandaloneCodeEditor>();

export function registerEditor(viewId: string, editor: Monaco.editor.IStandaloneCodeEditor): void {
  editors.set(viewId, editor);
}

export function unregisterEditor(viewId: string, editor: Monaco.editor.IStandaloneCodeEditor): void {
  if (editors.get(viewId) === editor) editors.delete(viewId);
}

/**
 * Open Monaco's built-in find widget on the editor mounted for `viewId`.
 * `withReplace` opens it with the replace row expanded (Ctrl+H behaviour);
 * otherwise only the find row is shown (Ctrl+F behaviour).
 */
export function openEditorFind(viewId: string, withReplace: boolean): void {
  const editor = editors.get(viewId);
  if (!editor) return;
  editor.focus();
  editor.trigger(
    'sandboxd',
    withReplace ? 'editor.action.startFindReplaceAction' : 'actions.find',
    null,
  );
}
