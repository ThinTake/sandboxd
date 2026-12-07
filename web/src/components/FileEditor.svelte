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
  import { ApiError, downloadFile, listFiles, parentPath, readFile, writeFile } from '../lib/api';
  import {
    baseName,
    classifyFile,
    extensionOf,
    formatSize,
    initialLoadPlan,
    isPathUnderDir,
    languageForPath,
    mimeForPath,
    retargetPathOnRename,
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
    openRequest = undefined,
    revealRequest = null,
    onActivePathChange = undefined,
    renameRequest = null,
    deleteRequest = null,
  }: {
    // Legacy open trigger: when a parent supplies `openRequest` (App does),
    // opening is driven by that nonce instead and `path` is ignored for
    // opening, so App can mirror the active tab back into it (FileManager
    // highlight) without re-opening tabs. Without `openRequest`, setting
    // `path` opens-or-activates as before.
    path?: string | null;
    // Bumped by App on every FileManager selection (and terminal link
    // click): open-or-activate `path` even when the path string the parent
    // passes via `path` is unchanged (re-clicking the selected file, or a
    // file whose tab was closed/backgrounded, must still reopen it).
    openRequest?: { path: string; nonce: number } | null;
    // Set by App when a terminal file-path link is clicked: open/reveal
    // `path` (via the `path` prop) and jump to `line`. The nonce makes a
    // repeat click on the same file/line re-trigger the jump.
    revealRequest?: { path: string; line?: number; nonce: number } | null;
    // Reports the active tab path (or null when no tab remains) so App can
    // keep the FileManager highlight in sync with editor tab switches and
    // closes.
    onActivePathChange?: (path: string | null) => void;
    // FileManager rename/delete sync, driven by App nonces.
    renameRequest?: { from: string; to: string; nonce: number } | null;
    deleteRequest?: { path: string; isDir: boolean; nonce: number } | null;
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
    // True for info tabs opened via the >10 MiB (HTTP 413) fallback, whose
    // file may be text rather than binary.
    oversized?: boolean;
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

  // Create (or replace) the Monaco model for an edit tab at `requested`.
  // The change handler closes over the path the model was created for;
  // rename-retargeting creates a fresh model so this stays correct.
  function createTabModel(requested: string, content: string): monaco.editor.ITextModel {
    const stale = models.get(requested);
    if (stale) {
      if (editor?.getModel() === stale) editor.setModel(null);
      stale.dispose();
      models.delete(requested);
    }
    const model = monaco.editor.createModel(
      content,
      languageForPath(requested),
      monaco.Uri.parse(`inmemory://sandboxd/${encodeURIComponent(requested)}`),
    );
    models.set(requested, model);
    model.onDidChangeContent(() => {
      const t = findTab(requested);
      if (t) t.dirty = model.getValue() !== t.original;
    });
    return model;
  }

  function disposeModelFor(p: string): void {
    const model = models.get(p);
    if (!model) return;
    if (editor?.getModel() === model) editor.setModel(null);
    model.dispose();
    models.delete(p);
  }

  // Best-effort metadata enrichment from the parent directory listing:
  // fills mod_time/permissions (and size when `includeSize`) from the
  // entry matching the basename. Any failure is non-fatal — callers keep
  // whatever metadata they already have.
  async function enrichFromParentListing(
    tab: EditorTab,
    requested: string,
    loadId: number,
    includeSize: boolean,
  ): Promise<void> {
    try {
      const listing = await listFiles(parentPath(requested));
      if (!currentTab(requested, loadId)) return; // closed/retargeted meanwhile
      const entry = listing.entries.find((e) => e.name === baseName(requested));
      if (!entry) return;
      if (includeSize) tab.size = entry.size;
      tab.modTime = entry.mod_time;
      tab.permissions = entry.permissions;
    } catch {
      // Non-fatal by design (preview/413 fallbacks must still render).
    }
  }

  // Load (or reload, after a rename-retarget) one tab's content.
  //
  // Load-order plan (see initialLoadPlan in fileKind.ts):
  //  1. Preview extensions (image/PDF/video/audio incl. SVG): skip the capped
  //     readFile (10 MiB server-side) entirely and download the raw bytes
  //     straight to a typed-blob preview, so media over the cap previews
  //     instead of erroring. NOTE: preview blobs are fully loaded into
  //     memory (no streaming/range requests) — accepted v1 behaviour.
  //  2. Everything else: readFile first → edit/info by the `binary` flag.
  //  3. HTTP 413 from that read: open an info tab (no blob download) with
  //     metadata from the parent listing.
  async function loadTab(tab: EditorTab, requested: string): Promise<void> {
    const loadId = nextLoadId++;
    tab.loadId = loadId;
    tab.status = 'loading';
    tab.error = '';
    tab.oversized = false;

    if (initialLoadPlan(requested) === 'preview') {
      tab.kind = classifyFile(requested, false);
      // Enrichment runs alongside the download; it never overrides the
      // blob-derived size.
      const enrichment = enrichFromParentListing(tab, requested, loadId, false);
      try {
        const blob = await downloadFile(requested);
        if (!currentTab(requested, loadId)) return; // closed meanwhile; drop blob
        // The server always sends application/octet-stream; re-wrap the
        // bytes with the extension's MIME type or browsers may download
        // PDFs instead of rendering them (and may refuse SVGs).
        const typed = new Blob([await blob.arrayBuffer()], { type: mimeForPath(requested) });
        if (!currentTab(requested, loadId)) return; // tab closed meanwhile; drop blob
        if (tab.previewUrl) {
          URL.revokeObjectURL(tab.previewUrl);
          tab.previewUrl = null;
        }
        tab.previewUrl = URL.createObjectURL(typed);
        tab.size = blob.size;
        tab.status = 'ready';
        await enrichment;
      } catch (err) {
        await enrichment;
        const current = currentTab(requested, loadId);
        if (current) {
          current.status = 'error';
          current.error = err instanceof Error ? err.message : String(err);
        }
      }
      return;
    }

    try {
      const data = await readFile(requested);
      const current = currentTab(requested, loadId);
      if (!current) return; // closed (or reopened) while loading — stale load

      tab.kind = classifyFile(requested, data.binary);
      tab.size = data.size;
      tab.modTime = data.mod_time;
      tab.permissions = data.permissions;

      if (tab.kind === 'edit') {
        tab.original = data.content;
        createTabModel(requested, data.content);
        tab.status = 'ready';
      } else {
        // Info-only binary: metadata above is all we render — deliberately
        // do NOT download the blob just to show this tab.
        tab.status = 'ready';
      }
    } catch (err) {
      const current = currentTab(requested, loadId);
      if (!current) return;
      if (err instanceof ApiError && initialLoadPlan(requested, err.status) === 'info-on-413') {
        // >10 MiB non-preview file: info tab from the parent listing entry
        // (path stays the requested one), never an error tab, no download.
        tab.kind = 'info';
        tab.oversized = true;
        tab.error = '';
        await enrichFromParentListing(tab, requested, loadId, true);
        if (!currentTab(requested, loadId)) return;
        tab.status = 'ready';
      } else {
        tab.status = 'error';
        tab.error = err instanceof Error ? err.message : String(err);
      }
    }
  }

  async function openTab(requested: string): Promise<void> {
    if (findTab(requested)) {
      // Already open: just activate it, preserving unsaved edits/model.
      activePath = requested;
      return;
    }

    const tab: EditorTab = {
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
      loadId: 0, // assigned by loadTab before its first await
    };
    tabs.push(tab);
    activePath = requested;
    // Pass the $state-proxied tab (as stored in `tabs`) into loadTab, not the
    // raw object created above: mutations through the raw reference bypass
    // Svelte 5's reactive proxies, so status transitions (loading -> ready)
    // would never re-render and the pane would stick on "Loading…".
    await loadTab(findTab(requested) ?? tab, requested);
  }

  // Open-request nonce from App: fires on every FileManager selection, so
  // re-clicking a file whose tab was closed (or is backgrounded) reopens /
  // reactivates it even when the path string is unchanged.
  let handledOpenNonce = 0;
  $effect(() => {
    const request = openRequest;
    if (!request || request.nonce === handledOpenNonce) return;
    handledOpenNonce = request.nonce;
    untrack(() => {
      void openTab(request.path);
    });
  });

  // Legacy fallback for parents that only set `path` (no openRequest):
  // the `path` prop opens-or-activates a tab. Disabled when the parent
  // supplies `openRequest` (App does), because App mirrors the active tab
  // back into `path` — re-opening from it would fight rename-retargeting.
  $effect(() => {
    if (openRequest !== undefined) return;
    const requested = path;
    if (!requested) return;
    untrack(() => {
      void openTab(requested);
    });
  });

  // Keep App's FileManager highlight in sync with the active tab (tab
  // switch/close/open). Closing the last tab reports null.
  $effect(() => {
    const current = activePath;
    untrack(() => {
      onActivePathChange?.(current);
    });
  });

  // Remove a tab without the dirty-confirm (rename/delete sync paths,
  // where the manager action was already confirmed by the user).
  function removeTabSilently(tab: EditorTab): void {
    disposeTab(tab);
    const idx = tabs.findIndex((t) => t.path === tab.path);
    if (idx >= 0) tabs.splice(idx, 1);
  }

  // Rename sync: retarget any open tab at/under `from` to the new path so
  // no stale-path tab remains (saving later must not recreate the old
  // path). Editable ready tabs keep their current content and
  // dirty/original state under a fresh Monaco model — undo history is
  // lost across the retarget (dispose + recreate), which is acceptable.
  // All other tabs (preview/info/error/loading) simply retarget the path
  // and refetch their preview/metadata via a fresh load.
  async function handleRename(from: string, to: string): Promise<void> {
    const matching = tabs.filter((t) => retargetPathOnRename(t.path, from, to) !== null);
    const reloads: Array<{ tab: EditorTab; newPath: string }> = [];
    for (const tab of matching) {
      const newPath = retargetPathOnRename(tab.path, from, to);
      if (!newPath) continue;
      const oldPath = tab.path;
      const wasActive = activePath === oldPath;
      // A tab already sitting at the destination path is stale (the
      // rename overwrote/moved onto it server-side): drop it silently so
      // the retargeted tab is the only one at the new path.
      const destination = tabs.find((t) => t.path === newPath && t.path !== oldPath);
      if (destination) removeTabSilently(destination);

      if (tab.kind === 'edit' && tab.status === 'ready') {
        const oldModel = models.get(oldPath);
        const value = oldModel ? oldModel.getValue() : tab.original;
        const original = tab.original;
        disposeModelFor(oldPath);
        tab.path = newPath;
        tab.name = baseName(newPath);
        tab.loadId = nextLoadId++; // invalidate any stale load continuations
        createTabModel(newPath, value);
        tab.original = original;
        tab.dirty = value !== original;
        if (wasActive) activePath = newPath;
      } else {
        disposeModelFor(oldPath);
        if (tab.previewUrl) {
          URL.revokeObjectURL(tab.previewUrl);
          tab.previewUrl = null;
        }
        tab.path = newPath;
        tab.name = baseName(newPath);
        tab.kind = classifyFile(newPath, false);
        tab.dirty = false;
        tab.original = '';
        tab.oversized = false;
        if (wasActive) activePath = newPath;
        reloads.push({ tab, newPath });
      }
    }
    await Promise.all(reloads.map(({ tab, newPath }) => loadTab(tab, newPath)));
  }

  let handledRenameNonce = 0;
  $effect(() => {
    const request = renameRequest;
    if (!request || request.nonce === handledRenameNonce) return;
    handledRenameNonce = request.nonce;
    untrack(() => {
      void handleRename(request.from, request.to);
    });
  });

  // Delete sync: close any open tab for the deleted path (for a directory,
  // everything under it) without an extra dirty-confirm — the delete
  // itself was already confirmed in the file manager.
  let handledDeleteNonce = 0;
  $effect(() => {
    const request = deleteRequest;
    if (!request || request.nonce === handledDeleteNonce) return;
    handledDeleteNonce = request.nonce;
    untrack(() => {
      const matching = tabs.filter(
        (t) =>
          t.path === request.path ||
          (request.isDir && isPathUnderDir(t.path, request.path)),
      );
      if (matching.length === 0) return;
      const matchingPaths = new Set(matching.map((t) => t.path));
      const activeIdx = activePath ? tabs.findIndex((t) => t.path === activePath) : -1;
      const activeRemoved = activePath !== null && matchingPaths.has(activePath);
      // Fallback mirrors closeTab: right neighbour, else left, else none.
      let fallback: string | null = activePath;
      if (activeRemoved) {
        const right = tabs.slice(activeIdx + 1).find((t) => !matchingPaths.has(t.path));
        const left = tabs
          .slice(0, activeIdx)
          .reverse()
          .find((t) => !matchingPaths.has(t.path));
        fallback = (right ?? left)?.path ?? null;
      }
      tabs = tabs.filter((t) => !matchingPaths.has(t.path));
      for (const tab of matching) disposeTab(tab);
      if (activeRemoved) activePath = fallback;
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
      {:else if activeTab.kind === 'preview-audio'}
        <div class="preview pad">
          {#if activeTab.previewUrl}
            <!-- svelte-ignore a11y_media_has_caption -->
            <audio src={activeTab.previewUrl} controls preload="metadata">
              Your browser does not support audio playback.
            </audio>
          {/if}
        </div>
      {:else if activeTab.kind === 'info'}
        <div class="info pad">
          <h2>{activeTab.name}</h2>
          <p class="muted">
            {#if activeTab.oversized}
              File is too large to open in the editor (over 10 MiB). Use Download to save it.
            {:else}
              Binary file — no preview available. Use Download to save it.
            {/if}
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
              {#if activeTab.oversized}
                {extensionOf(activeTab.path)
                  ? `.${extensionOf(activeTab.path)}`
                  : '(no extension)'}
              {:else}
                {extensionOf(activeTab.path)
                  ? `.${extensionOf(activeTab.path)} (binary)`
                  : 'binary (no extension)'}
              {/if}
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
  .preview audio {
    width: 100%;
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
