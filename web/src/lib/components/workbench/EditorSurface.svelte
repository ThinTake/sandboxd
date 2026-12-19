<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import * as monaco from 'monaco-editor/editor/editor.api';
  import EditorWorker from 'monaco-editor/editor/editor.worker?worker';
  import JsonWorker from 'monaco-editor/language/json/json.worker?worker';
  // Only the languages mapped by languageForPath are registered. The
  // Monarch tokenizers load lazily; JSON gets the validation worker.
  import 'monaco-editor/languages/definitions/typescript/register.js';
  import 'monaco-editor/languages/definitions/javascript/register.js';
  import 'monaco-editor/languages/definitions/yaml/register.js';
  import 'monaco-editor/languages/definitions/markdown/register.js';
  import 'monaco-editor/languages/definitions/html/register.js';
  import 'monaco-editor/languages/definitions/css/register.js';
  import 'monaco-editor/languages/definitions/scss/register.js';
  import 'monaco-editor/languages/definitions/go/register.js';
  import 'monaco-editor/languages/definitions/python/register.js';
  import 'monaco-editor/languages/definitions/rust/register.js';
  import 'monaco-editor/languages/definitions/shell/register.js';
  import 'monaco-editor/languages/definitions/cpp/register.js';
  import 'monaco-editor/languages/definitions/java/register.js';
  import 'monaco-editor/languages/definitions/xml/register.js';
  import 'monaco-editor/languages/definitions/sql/register.js';
  import 'monaco-editor/languages/definitions/ini/register.js';
  import 'monaco-editor/language/json/monaco.contribution';
  // Registers Monaco's find widget and replace actions (Ctrl/Cmd+F, Ctrl+H,
  // replace all, regex, case/word options). editor.api alone omits them.
  // The codicon stylesheet supplies the codicon font/base class used by the
  // find widget buttons; without it the action icons render as empty boxes.
  import 'monaco-editor/features/codicon/register.js';
  import 'monaco-editor/features/find/register.js';
  import { registerEditor, unregisterEditor } from '#lib/state/editorActions.js';
  import {
    clearEditorViewState,
    getEditorViewState,
    setEditorViewState,
  } from '#lib/state/editorViewState.js';
  import { preferences } from '#lib/state/preferences.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';

  globalThis.MonacoEnvironment = {
    getWorker(_workerId: string, label: string): Worker {
      if (label === 'json') return new JsonWorker();
      return new EditorWorker();
    },
  };

  let { viewId, docId }: { viewId: string; docId: string } = $props();

  let host: HTMLDivElement;
  let editor = $state.raw<monaco.editor.IStandaloneCodeEditor | null>(null);

  onMount(() => {
    const model = workbench.getModel(docId);
    if (!model || !host) return;
    const ed = monaco.editor.create(host, {
      theme: 'vs-dark',
      automaticLayout: true,
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      wordWrap: preferences.wordWrap ? 'on' : 'off',
      fontSize: 13,
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, 'Liberation Mono', monospace",
      padding: { top: 8 },
      model,
    });
    ed.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => {
      void workbench.saveDocument(docId);
    });
    // View state belongs to a tab view, not to the document: switching tabs
    // disposes the editor instance and returning restores cursor, selection,
    // scroll position and folds from this module-level cache.
    const saved = getEditorViewState(viewId);
    if (saved) ed.restoreViewState(saved);
    registerEditor(viewId, ed);
    editor = ed;
    requestAnimationFrame(() => ed.layout());
  });

  onDestroy(() => {
    const ed = editor;
    if (ed) {
      unregisterEditor(viewId, ed);
      // Save cursor/selection only for tabs that still exist (switching
      // tabs); a closed/replaced view must not leave stale state behind.
      if (workbench.tabViews[viewId]) {
        setEditorViewState(viewId, ed.saveViewState() ?? null);
      } else {
        clearEditorViewState(viewId);
      }
      ed.dispose();
    }
    editor = null;
  });

  $effect(() => {
    const wordWrap = preferences.wordWrap ? 'on' : 'off';
    editor?.updateOptions({ wordWrap });
  });

  $effect(() => {
    const request = workbench.reveals[viewId];
    const ed = editor;
    if (!request || !ed) return;
    requestAnimationFrame(() => {
      if (!editor) return;
      const model = editor.getModel();
      if (!model) return;
      if (request.line !== undefined && request.line >= 1 && request.line <= model.getLineCount()) {
        editor.revealLineInCenter(request.line);
        editor.setPosition({ lineNumber: request.line, column: 1 });
      }
      if (request.focus) editor.focus();
      workbench.clearReveal(viewId, request.nonce);
    });
  });
</script>

<div bind:this={host} class="h-full min-h-0 w-full"></div>
