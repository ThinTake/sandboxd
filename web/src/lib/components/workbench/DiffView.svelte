<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import * as monaco from 'monaco-editor/editor/editor.api';
  import '#lib/monacoEnv.js';
  import { languageForPath } from '#lib/fileKind.js';
  import { preferences } from '#lib/state/preferences.svelte.js';
  import { isMobile } from '#lib/state/viewport.svelte.js';

  let {
    viewId,
    path,
    original,
    modified,
  }: {
    viewId: string;
    path: string;
    original: string;
    modified: string;
  } = $props();

  let host: HTMLDivElement;
  let diffEditor = $state.raw<monaco.editor.IDiffEditor | null>(null);
  let originalModel: monaco.editor.ITextModel | null = null;
  let modifiedModel: monaco.editor.ITextModel | null = null;

  function createModel(value: string, side: string): monaco.editor.ITextModel {
    return monaco.editor.createModel(
      value,
      languageForPath(path),
      monaco.Uri.parse(`inmemory://sandboxd/diff/${encodeURIComponent(viewId)}/${side}`),
    );
  }

  onMount(() => {
    originalModel = createModel(original, 'original');
    modifiedModel = createModel(modified, 'modified');
    const ed = monaco.editor.createDiffEditor(host, {
      theme: 'vs-dark',
      automaticLayout: true,
      readOnly: true,
      originalEditable: false,
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      wordWrap: preferences.wordWrap ? 'on' : 'off',
      diffWordWrap: 'inherit',
      renderSideBySide: !isMobile.current,
      useInlineViewWhenSpaceIsLimited: true,
      fontSize: 13,
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, 'Liberation Mono', monospace",
      padding: { top: 8 },
    });
    ed.setModel({ original: originalModel, modified: modifiedModel });
    diffEditor = ed;
    requestAnimationFrame(() => ed.layout());
  });

  // Refresh an open diff tab when its data is reloaded after a git action.
  $effect(() => {
    const nextOriginal = original;
    const nextModified = modified;
    const ed = diffEditor;
    if (!ed || !originalModel || !modifiedModel) return;
    if (originalModel.getValue() !== nextOriginal) originalModel.setValue(nextOriginal);
    if (modifiedModel.getValue() !== nextModified) modifiedModel.setValue(nextModified);
  });

  $effect(() => {
    const ed = diffEditor;
    if (!ed) return;
    ed.updateOptions({
      wordWrap: preferences.wordWrap ? 'on' : 'off',
      diffWordWrap: 'inherit',
      renderSideBySide: !isMobile.current,
    });
  });

  onDestroy(() => {
    diffEditor?.dispose();
    diffEditor = null;
    originalModel?.dispose();
    modifiedModel?.dispose();
    originalModel = null;
    modifiedModel = null;
  });
</script>

<div bind:this={host} class="h-full min-h-0 w-full"></div>
