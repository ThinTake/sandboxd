<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import * as monaco from 'monaco-editor/editor/editor.api';
  import EditorWorker from 'monaco-editor/editor/editor.worker?worker';
  import JsonWorker from 'monaco-editor/language/json/json.worker?worker';
  // Register only the languages we map to (see languageForPath in
  // lib/fileKind.ts). Each register module is tiny; the actual Monarch
  // tokenizer loads lazily as its own chunk when the language is first used.
  // Monaco ships no TOML grammar, so `toml` maps to `ini` in fileKind.ts.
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
  // JSON is a full language feature (validation/formatting), not a basic
  // tokenizer, so it needs its contribution plus the `json` label worker.
  // TS/CSS/HTML deliberately use the basic tokenizers only — no service
  // workers for those.
  import 'monaco-editor/language/json/monaco.contribution';
  import { downloadFile, readFile, writeFile } from '../lib/api';
  import {
    baseName,
    classifyFile,
    extensionOf,
    formatSize,
    languageForPath,
    type FileKind,
  } from '../lib/fileKind';

  // Vite-style Monaco worker wiring, bundled locally (no CDN):
  // the core editor worker handles everything except JSON validation,
  // which is served by the dedicated JSON worker.
  globalThis.MonacoEnvironment = {
    getWorker(_workerId: string, label: string): Worker {
      if (label === 'json') return new JsonWorker();
      return new EditorWorker();
    },
  };

  let {
    path = null,
    revealRequest = null,
  }: {
    path?: string | null;
    // Set by App when a terminal file-path link is clicked: open/reveal
    // `path` (via the `path` prop) and jump to `line`. The nonce makes a
    // repeat click on the same file/line re-trigger the jump.
    revealRequest?: { path: string; line?: number; nonce: number } | null;
  } = $props();

  interface EditorTab {
    path: string;
    name: string;
    kind: FileKind;
    status: 'loading' | 'ready' | 'error';
    error: string;
    dirty: boolean;
    saving: boolean;
    previewUrl: string | null;
    size: number;
    modTime: string;
    permissions: string;
    original: string;
    // Distinguishes overlapping loads of the same path (close + reopen
    // while a read is in flight): continuations only apply to their own load.
    loadId: number;
  }

  let tabs = $state<EditorTab[]>([]);
  let activePath = $state<string | null>(null);
  const activeTab = $derived(tabs.find((t) => t.path === activePath) ?? null);
  const showEditor = $derived(
    activeTab?.kind === 'edit' && activeTab.status === 'ready',
  );

  // One Monaco editor instance reused across all edit tabs via setModel().
  // The host element stays mounted (hidden with CSS) so switching tabs never
  // reparents Monaco's DOM.
  let editorHost = $state<HTMLElement | null>(null);
  let editor: monaco.editor.IStandaloneCodeEditor | null = null;
  // One text model per open edit tab (revisiting a tab restores its edits
  // and undo history). Kept outside $state: Monaco models are class
  // instances and only their dirty flag needs to be reactive.
  const models = new Map<string, monaco.editor.ITextModel>();
  let nextLoadId = 1;
  // Nonce of the last terminal reveal request already acted on, so one
  // request jumps exactly once while a fresh click (new nonce) re-jumps.
  let handledRevealNonce = 0;

  function findTab(p: string): EditorTab | undefined {
    return tabs.find((t) => t.path === p);
  }

  // The tab for `p` belonging to load `loadId`, if it is still open.
  function currentTab(p: string, loadId: number): EditorTab | undefined {
    const tab = findTab(p);
    return tab && tab.loadId === loadId ? tab : undefined;
  }

  async function openTab(requested: string): Promise<void> {
    if (findTab(requested)) {
      // Already open: just activate it, preserving unsaved edits/model.
      activePath = requested;
      return;
    }

    const loadId = nextLoadId++;
    tabs.push({
      path: requested,
      name: baseName(requested),
      kind: classifyFile(requested, false),
      status: 'loading',
      error: '',
      dirty: false,
      saving: false,
      previewUrl: null,
      size: 0,
      modTime: '',
      permissions: '',
      original: '',
      loadId,
    });
    activePath = requested;

    try {
      const data = await readFile(requested);
      const tab = currentTab(requested, loadId);
      if (!tab) return; // closed (or reopened) while loading — stale load

      tab.kind = classifyFile(requested, data.binary);
      tab.size = data.size;
      tab.modTime = data.mod_time;
      tab.permissions = data.permissions;

      if (tab.kind.startsWith('preview-')) {
        // Fetch the raw bytes (cookie-authed) for the blob preview. SVG is
        // text on the wire but still goes through here so it renders as an
        // image, per the classification order.
        const blob = await downloadFile(requested);
        const current = currentTab(requested, loadId);
        if (!current) return; // tab closed meanwhile; drop the blob
        current.previewUrl = URL.createObjectURL(blob);
        current.status = 'ready';
      } else if (tab.kind === 'edit') {
        tab.original = data.content;
        const model = monaco.editor.createModel(
          data.content,
          languageForPath(requested),
          monaco.Uri.parse(`inmemory://sandboxd/${encodeURIComponent(requested)}`),
        );
        models.set(requested, model);
        model.onDidChangeContent(() => {
          const t = findTab(requested);
          if (t) t.dirty = model.getValue() !== t.original;
        });
        tab.status = 'ready';
      } else {
        // Info-only binary: metadata above is all we render — deliberately
        // do NOT download the blob just to show this tab.
        tab.status = 'ready';
      }
    } catch (err) {
      const tab = currentTab(requested, loadId);
      if (tab) {
        tab.status = 'error';
        tab.error = err instanceof Error ? err.message : String(err);
      }
    }
  }

  // The `path` prop (set by App/FileManager clicks) opens-or-activates a tab.
  $effect(() => {
    const requested = path;
    if (!requested) return;
    untrack(() => {
      void openTab(requested);
    });
  });

  // Keep the single Monaco editor attached to the active tab's model.
  $effect(() => {
    const tab = activeTab;
    if (!editorHost || !tab || tab.kind !== 'edit' || tab.status !== 'ready') {
      return;
    }
    const model = models.get(tab.path);
    if (!model) return;

    if (!editor) {
      editor = monaco.editor.create(editorHost, {
        theme: 'vs-dark',
        automaticLayout: true,
        minimap: { enabled: false },
        scrollBeyondLastLine: false,
        fontSize: 13,
        model,
      });
      editor.addCommand(
        monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS,
        () => void saveActive(),
      );
    } else if (editor.getModel() !== model) {
      editor.setModel(model);
    }
    const ed = editor;
    // The host was display:none while another kind of tab was active.
    requestAnimationFrame(() => ed.layout());
  });

  // Terminal file-link reveal: jump to the requested line once the
  // target is the active editable tab and its model is attached to the
  // editor. Requests that are stale by the time they are considered —
  // a different file is active, the tab is a preview/info tab, or the
  // line is out of range — are ignored; everything else about the tab
  // behaviour above is untouched. The jump is deferred to animation
  // frames so the model-attach effect above can run first when a file
  // was just opened (creating/swapping the editor model), with a few
  // retries while that swap is still pending.
  $effect(() => {
    const request = revealRequest;
    if (!request || request.nonce === handledRevealNonce) return;
    const tab = activeTab;
    if (!tab || tab.path !== request.path) return;
    if (tab.kind !== 'edit' || tab.status !== 'ready') return;
    if (request.line === undefined) {
      handledRevealNonce = request.nonce;
      return;
    }
    const model = models.get(tab.path);
    if (!model) return;
    if (request.line < 1 || request.line > model.getLineCount()) {
      handledRevealNonce = request.nonce;
      return;
    }
    handledRevealNonce = request.nonce;
    const targetPath = tab.path;
    const line = request.line;
    const attemptJump = (remainingAttempts: number) => {
      requestAnimationFrame(() => {
        const currentTab = findTab(targetPath);
        if (!currentTab || activePath !== targetPath) return;
        if (currentTab.kind !== 'edit' || currentTab.status !== 'ready') return;
        const currentModel = models.get(targetPath);
        const ed = editor;
        if (!ed || !currentModel || ed.getModel() !== currentModel) {
          if (remainingAttempts > 0) attemptJump(remainingAttempts - 1);
          return;
        }
        if (line < 1 || line > currentModel.getLineCount()) return;
        ed.revealLineInCenter(line);
        ed.setPosition({ lineNumber: line, column: 1 });
        ed.focus();
      });
    };
    attemptJump(10);
  });

  async function saveActive(): Promise<void> {
    const tab = activeTab;
    if (!tab || tab.kind !== 'edit' || tab.status !== 'ready' || tab.saving) {
      return;
    }
    const model = models.get(tab.path);
    if (!model) return;

    const content = model.getValue();
    tab.saving = true;
    tab.error = '';
    try {
      await writeFile(tab.path, content);
      tab.original = content;
      // The user may have typed more while the PUT was in flight.
      tab.dirty = model.getValue() !== tab.original;
    } catch (err) {
      tab.error = err instanceof Error ? err.message : String(err);
    } finally {
      tab.saving = false;
    }
  }

  async function downloadActive(): Promise<void> {
    const tab = activeTab;
    if (!tab) return;
    try {
      const blob = await downloadFile(tab.path);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = tab.name;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      tab.error = err instanceof Error ? err.message : String(err);
    }
  }

  function disposeTab(tab: EditorTab): void {
    const model = models.get(tab.path);
    if (model) {
      if (editor?.getModel() === model) editor.setModel(null);
      model.dispose();
      models.delete(tab.path);
    }
    if (tab.previewUrl) {
      URL.revokeObjectURL(tab.previewUrl);
      tab.previewUrl = null;
    }
  }

  function closeTab(toClose: string, event?: MouseEvent): void {
    event?.stopPropagation();
    const idx = tabs.findIndex((t) => t.path === toClose);
    if (idx < 0) return;
    const tab = tabs[idx];
    if (tab.dirty && !window.confirm(`Discard unsaved changes to ${tab.path}?`)) {
      return;
    }
    disposeTab(tab);
    tabs.splice(idx, 1);
    if (activePath === toClose) {
      // Activate the right neighbour, else the left, else nothing.
      const next = tabs[idx] ?? tabs[idx - 1] ?? null;
      activePath = next ? next.path : null;
    }
  }

  onDestroy(() => {
    editor?.dispose();
    editor = null;
    for (const model of models.values()) model.dispose();
    models.clear();
    for (const tab of tabs) {
      if (tab.previewUrl) URL.revokeObjectURL(tab.previewUrl);
    }
  });
</script>

<div class="editor">
  {#if tabs.length > 0}
    <div class="tabs" aria-label="Open files">
      {#each tabs as tab (tab.path)}
        <div
          class="tab"
          class:active={tab.path === activePath}
          title={tab.path}
        >
          <button
            type="button"
            class="tab-main"
            aria-current={tab.path === activePath ? 'true' : undefined}
            onclick={() => (activePath = tab.path)}
          >
            {#if tab.dirty}<span class="dirty" title="Unsaved changes">●</span
              >{/if}
            <span class="tab-name">{tab.name}</span>
          </button>
          <button
            type="button"
            class="tab-close"
            aria-label="Close {tab.name}"
            onclick={(e) => closeTab(tab.path, e)}>×</button
          >
        </div>
      {/each}
    </div>
  {/if}
  <div class="bar">
    <span class="path" title={activeTab?.path ?? ''}>
      {#if activeTab}
        {activeTab.path}
      {:else}
        <span class="muted">No file selected</span>
      {/if}
    </span>
    {#if activeTab}
      {#if activeTab.kind === 'edit'}
        <button
          type="button"
          onclick={() => void saveActive()}
          disabled={!activeTab.dirty || activeTab.saving}
        >
          {activeTab.saving ? 'Saving…' : 'Save'}
        </button>
      {/if}
      <button type="button" onclick={() => void downloadActive()}>Download</button>
    {/if}
  </div>
  {#if activeTab?.error}
    <p class="error" role="alert">{activeTab.error}</p>
  {/if}
  <div class="monaco-host" class:hidden={!showEditor} bind:this={editorHost}></div>
  {#if !showEditor}
    <div class="pane">
      {#if !activeTab}
        <p class="muted pad">Select a file in the file manager to view or edit it.</p>
      {:else if activeTab.status === 'loading'}
        <p class="muted pad">Loading…</p>
      {:else if activeTab.status === 'error'}
        <p class="muted pad">Could not load {activeTab.path}.</p>
      {:else if activeTab.kind === 'preview-image'}
        <div class="preview pad">
          {#if activeTab.previewUrl}
            <img src={activeTab.previewUrl} alt={activeTab.path} />
          {/if}
        </div>
      {:else if activeTab.kind === 'preview-pdf'}
        <div class="preview pad">
          {#if activeTab.previewUrl}
            <!-- PDF preview via the browser's built-in viewer. -->
            <iframe src={activeTab.previewUrl} title={activeTab.path}></iframe>
          {/if}
        </div>
      {:else if activeTab.kind === 'preview-video'}
        <div class="preview pad">
          {#if activeTab.previewUrl}
            <!-- svelte-ignore a11y_media_has_caption -->
            <video src={activeTab.previewUrl} controls preload="metadata">
              Your browser does not support video playback.
            </video>
          {/if}
        </div>
      {:else if activeTab.kind === 'info'}
        <div class="info pad">
          <h2>{activeTab.name}</h2>
          <p class="muted">
            Binary file — no preview available. Use Download to save it.
          </p>
          <dl>
            <dt>Name</dt>
            <dd>{activeTab.name}</dd>
            <dt>Path</dt>
            <dd title={activeTab.path}>{activeTab.path}</dd>
            <dt>Size</dt>
            <dd>{formatSize(activeTab.size)} ({activeTab.size} bytes)</dd>
            <dt>Modified</dt>
            <dd>
              {activeTab.modTime
                ? new Date(activeTab.modTime).toLocaleString()
                : '—'}
            </dd>
            <dt>Permissions</dt>
            <dd>{activeTab.permissions || '—'}</dd>
            <dt>Type</dt>
            <dd>
              {extensionOf(activeTab.path)
                ? `.${extensionOf(activeTab.path)} (binary)`
                : 'binary (no extension)'}
            </dd>
          </dl>
        </div>
      {/if}
    </div>
  {/if}
</div>

<style>
  .editor {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }
  .tabs {
    display: flex;
    align-items: stretch;
    gap: 2px;
    padding: 0.3rem 0.4rem 0;
    overflow-x: auto;
    flex: none;
  }
  .tab {
    display: flex;
    align-items: center;
    background: #232323;
    border: 1px solid #333;
    border-bottom: none;
    border-radius: 6px 6px 0 0;
    min-width: 0;
  }
  .tab.active {
    background: #2b2b2b;
    border-color: #4a4a4a;
  }
  .tab-main {
    display: flex;
    align-items: center;
    gap: 0.3rem;
    background: transparent;
    border: none;
    border-radius: 6px 0 0 0;
    padding: 0.3rem 0.2rem 0.3rem 0.55rem;
    font-size: 0.8rem;
    white-space: nowrap;
    min-width: 0;
  }
  .tab-main:hover {
    background: transparent;
  }
  .tab-name {
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .tab-close {
    background: transparent;
    border: none;
    border-radius: 0 6px 0 0;
    padding: 0.3rem 0.45rem 0.3rem 0.3rem;
    font-size: 0.85rem;
    line-height: 1;
    color: #9a9a9a;
  }
  .tab-close:hover {
    background: transparent;
    color: #e6e6e6;
  }
  .bar {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.45rem 0.5rem;
    border-bottom: 1px solid #333;
  }
  .path {
    margin-right: auto;
    font-size: 0.85rem;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .dirty {
    color: #fab005;
    font-size: 0.65rem;
  }
  .bar button {
    font-size: 0.78rem;
    padding: 0.25rem 0.5rem;
  }
  .error {
    color: #ff8787;
    margin: 0;
    padding: 0.4rem 0.55rem;
    font-size: 0.82rem;
  }
  .muted {
    color: #9a9a9a;
  }
  .pad {
    padding: 0.6rem;
  }
  .monaco-host {
    flex: 1;
    min-height: 0;
  }
  .monaco-host.hidden {
    display: none;
  }
  .pane {
    flex: 1;
    min-height: 0;
    overflow: auto;
  }
  .preview img {
    max-width: 100%;
    height: auto;
  }
  .preview iframe {
    width: 100%;
    height: 100%;
    min-height: 300px;
    border: 1px solid #333;
    background: #fff;
  }
  .preview video {
    max-width: 100%;
    max-height: 100%;
    background: #000;
  }
  .info h2 {
    font-size: 1rem;
    margin: 0.2rem 0 0.4rem;
    overflow-wrap: anywhere;
  }
  .info dl {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.3rem 1rem;
    margin: 0.8rem 0 0;
    font-size: 0.85rem;
  }
  .info dt {
    color: #9a9a9a;
  }
  .info dd {
    margin: 0;
    overflow-wrap: anywhere;
  }
</style>
