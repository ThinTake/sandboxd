<script lang="ts">
  import { onMount } from 'svelte';
  import { Terminal, type ILink, type ILinkHandler } from '@xterm/xterm';
  import { FitAddon } from '@xterm/addon-fit';
  import { WebLinksAddon } from '@xterm/addon-web-links';
  import '@xterm/xterm/css/xterm.css';
  import {
    createTerminal,
    deleteTerminal,
    listFiles,
    listTerminals,
    parentPath,
    renameTerminal,
    terminalWsUrl,
    type TerminalInfo,
  } from '../lib/api';
  import { baseName } from '../lib/fileKind';
  import {
    classifyLinkText,
    findLinks,
    isMacPlatform,
    linkRequiresModifier,
    requiredModifierName,
    resolveFilePath,
    shouldActivateLink,
  } from '../lib/links';

  let { onOpenFile }: { onOpenFile?: (path: string, line?: number) => void } = $props();

  interface PaneRecord {
    term: Terminal;
    fit: FitAddon;
    ws: WebSocket | null;
    container: HTMLElement;
    observer: ResizeObserver;
    destroyed: boolean;
    exited: boolean;
    reconnectTimer: ReturnType<typeof setTimeout> | null;
    reconnectDelay: number;
    lastCols: number;
    lastRows: number;
  }

  let terminals = $state<TerminalInfo[]>([]);
  let activeId = $state<string | null>(null);
  let error = $state('');
  let editingId = $state<string | null>(null);
  let editTitle = $state('');

  const panes = new Map<string, PaneRecord>();

  /**
   * Open a file path in the editor: resolve it against this session's
   * cwd and open it only when the existence check finds a matching
   * non-directory entry; otherwise activation is a silent no-op.
   */
  async function openFilePath(sessionId: string, rawPath: string, line?: number) {
    if (!rawPath || !onOpenFile) return;
    const cwd = terminals.find((t) => t.id === sessionId)?.cwd ?? '';
    const resolved = resolveFilePath(cwd, rawPath);
    const name = baseName(resolved);
    if (!name) return;
    try {
      const listing = await listFiles(parentPath(resolved));
      const exists = listing.entries.some((entry) => entry.name === name && !entry.is_dir);
      if (!exists) return;
    } catch {
      return;
    }
    onOpenFile(resolved, line);
  }

  /**
   * Shared link activation (the xterm link-handling guide's `activate`):
   * requires Cmd on macOS / Ctrl elsewhere — `shouldActivateLink` also
   * enforces the http/https/file allowlist, so plain clicks (text
   * selection) and arbitrary schemes never navigate. http/https opens in
   * a new tab; file paths (from `file://` URIs or scheme-less OSC 8
   * text) go through the existence-checked editor open above.
   */
  function activateLinkText(sessionId: string, event: MouseEvent, text: string, isMac: boolean) {
    if (!shouldActivateLink(text, event, isMac)) return;
    const classified = classifyLinkText(text);
    if (classified.kind === 'url') {
      window.open(classified.url, '_blank', 'noopener,noreferrer');
    } else if (classified.kind === 'file') {
      void openFilePath(sessionId, classified.rawPath, classified.line);
    }
    // 'other' cannot reach here: shouldActivateLink already rejected it.
  }

  function fitAndResize(record: PaneRecord) {
    if (record.destroyed) return;
    if (record.container.clientWidth < 50 || record.container.clientHeight < 50) return;
    try {
      record.fit.fit();
    } catch {
      return;
    }
    const dims = record.fit.proposeDimensions();
    if (!dims || dims.cols < 2 || dims.rows < 2) return;
    record.term.resize(dims.cols, dims.rows);
    if (
      record.ws &&
      record.ws.readyState === WebSocket.OPEN &&
      (dims.cols !== record.lastCols || dims.rows !== record.lastRows)
    ) {
      record.lastCols = dims.cols;
      record.lastRows = dims.rows;
      record.ws.send(JSON.stringify({ type: 'resize', cols: dims.cols, rows: dims.rows }));
    }
  }

  function scheduleReconnect(id: string, record: PaneRecord) {
    if (record.destroyed || record.exited) return;
    if (record.reconnectTimer) return;
    const delay = record.reconnectDelay;
    record.reconnectDelay = Math.min(record.reconnectDelay * 2, 10_000);
    record.reconnectTimer = setTimeout(() => {
      record.reconnectTimer = null;
      if (record.destroyed || record.exited) return;
      void verifyThenReconnect(id, record);
    }, delay);
  }

  // Before reconnecting, verify the session still exists: a deleted or
  // restarted session 404s the WS handshake forever, so if the terminal
  // list loads and this id is absent, stop reconnecting and refresh the
  // list (removing the pane drives its cleanup/disposal). If the list
  // call itself fails (server briefly down/transient), fall through to
  // the normal connect attempt — the existing backoff paces the next
  // cycle, so this never busy-loops.
  async function verifyThenReconnect(id: string, record: PaneRecord) {
    try {
      const list = await listTerminals();
      if (record.destroyed || record.exited) return;
      if (!list.some((t) => t.id === id)) {
        try {
          await refreshList();
        } catch {
          // Refresh raced a transient outage; retry the whole cycle later.
          scheduleReconnect(id, record);
        }
        return;
      }
    } catch {
      // Transient list failure: keep the existing backoff retry below.
    }
    if (!record.destroyed && !record.exited) {
      connect(id, record, true);
    }
  }

  function connect(id: string, record: PaneRecord, isReconnect: boolean) {
    // On reconnect the server replays the scrollback ring; reset the local
    // emulator first so the replay does not duplicate earlier output. The
    // shell itself is never touched by a socket drop or a page reload.
    if (isReconnect) {
      try {
        record.term.reset();
      } catch {
        // ignore; replay will still render
      }
    }
    const ws = new WebSocket(terminalWsUrl(id));
    ws.binaryType = 'arraybuffer';
    record.ws = ws;

    ws.onopen = () => {
      record.reconnectDelay = 1_000;
      fitAndResize(record);
    };

    ws.onmessage = (event: MessageEvent) => {
      if (typeof event.data === 'string') {
        // Text frames are JSON control frames: {"type":"exit","code":N}.
        try {
          const control = JSON.parse(event.data) as { type?: string; code?: number };
          if (control.type === 'exit') {
            record.exited = true;
            record.term.writeln(`\r\n[process exited with code ${control.code ?? 0}]`);
            void refreshList().catch(() => {});
          }
        } catch {
          record.term.write(event.data);
        }
      } else if (event.data instanceof ArrayBuffer) {
        // Binary frames are raw terminal output.
        record.term.write(new Uint8Array(event.data));
      } else if (event.data instanceof Blob) {
        void event.data.arrayBuffer().then((buf) => record.term.write(new Uint8Array(buf)));
      }
    };

    ws.onerror = () => {
      try {
        ws.close();
      } catch {
        // onclose drives the reconnect
      }
    };

    ws.onclose = () => {
      if (record.ws === ws) record.ws = null;
      scheduleReconnect(id, record);
    };
  }

  // Cache one attachment function per session id: {@attach} re-runs when
  // the attachment expression yields a new function, and recreating the
  // xterm/WS pair on every list refresh would churn otherwise-stable panes.
  const attachmentCache = new Map<string, (container: HTMLElement) => () => void>();

  function attachTerminal(id: string) {
    const cached = attachmentCache.get(id);
    if (cached) return cached;
    const attachment = (container: HTMLElement) => {
      const term = new Terminal({
        fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
        fontSize: 13,
        cursorBlink: true,
        theme: { background: '#111111', foreground: '#e6e6e6' },
      });
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(container);

      const record: PaneRecord = {
        term,
        fit,
        ws: null,
        container,
        observer: null as unknown as ResizeObserver,
        destroyed: false,
        exited: false,
        reconnectTimer: null,
        reconnectDelay: 1_000,
        lastCols: 0,
        lastRows: 0,
      };
      panes.set(id, record);

      const dataDisposable = term.onData((data: string) => {
        if (record.ws && record.ws.readyState === WebSocket.OPEN) {
          record.ws.send(new TextEncoder().encode(data));
        }
      });

      // --- Link handling, following the xterm.js link-handling guide ----
      // One shared handler per pane drives every mechanism below. Its
      // activate enforces the guide's modifier requirement (Cmd on
      // macOS, Ctrl elsewhere) plus an http/https/file allowlist, so a
      // plain click/selection never navigates. Hover shows the guide's
      // popup with the link text and the modifier hint.
      const isMac = isMacPlatform();
      let linkPopup: HTMLDivElement | null = null;
      function removeLinkPopup() {
        linkPopup?.remove();
        linkPopup = null;
      }
      function showLinkPopup(event: MouseEvent, text: string) {
        if (record.destroyed) return;
        removeLinkPopup();
        const popup = document.createElement('div');
        popup.classList.add('xterm-link-popup', 'xterm-hover');
        // textContent, never innerHTML: the text comes from terminal output.
        popup.textContent = text;
        if (linkRequiresModifier()) {
          popup.appendChild(document.createElement('br'));
          const hint = document.createElement('i');
          hint.textContent = `(${requiredModifierName(isMac)}+Click to open link)`;
          popup.appendChild(hint);
        }
        container.appendChild(popup);
        // Position near the mouse, clamped/flipped inside the pane.
        const rect = container.getBoundingClientRect();
        const mouseX = event.clientX - rect.left;
        const mouseY = event.clientY - rect.top;
        const popupWidth = popup.offsetWidth;
        const popupHeight = popup.offsetHeight;
        let top = mouseY + 25;
        if (top + popupHeight > container.clientHeight - 4) top = mouseY - popupHeight - 12;
        const left = Math.max(
          4,
          Math.min(mouseX, Math.max(4, container.clientWidth - popupWidth - 4)),
        );
        top = Math.max(4, Math.min(top, Math.max(4, container.clientHeight - popupHeight - 4)));
        popup.style.left = `${left}px`;
        popup.style.top = `${top}px`;
        linkPopup = popup;
      }

      const linkHandler: ILinkHandler = {
        activate: (event, text) => activateLinkText(id, event, text, isMac),
        hover: (event, text) => showLinkPopup(event, text),
        leave: () => removeLinkPopup(),
        // Only so `file://` OSC 8 hyperlinks reach `activate` at all; the
        // allowlist inside `shouldActivateLink` (http/https/file, plus
        // scheme-less file paths) is the actual gate — arbitrary schemes
        // such as javascript:/data: are never opened.
        allowNonHttpProtocols: true,
      };

      // Implicit URL-pattern links. The installed v0.12 API differs from
      // the website snippet: `new WebLinksAddon(handler, options)` where
      // options is `{ hover, leave, urlRegex? }` — there are no
      // `activate`/`allowNonHttpProtocols` fields on the addon options
      // (those live on the core ILinkHandler below). The addon's default
      // regex only matches http/https URLs.
      term.loadAddon(
        new WebLinksAddon((event, uri) => activateLinkText(id, event, uri, isMac), {
          hover: (event, text) => showLinkPopup(event, text),
          leave: () => removeLinkPopup(),
        }),
      );
      // Explicit OSC 8 hyperlinks route through the same shared handler.
      term.options.linkHandler = linkHandler;

      // Custom provider, now restricted to file links (`kind === 'file'`)
      // so implicit URLs are owned solely by WebLinksAddon. Double
      // activation cannot happen: the addon's regex matches only
      // http(s):// URLs while `findLinks` masks URL ranges out of file
      // scanning, so the two providers' link sets are disjoint by
      // construction; and this provider is registered after the addon,
      // so xterm's linkifier keeps a single current link (the earlier
      // provider's) when ranges would intersect. Known limitation:
      // link providers are per-buffer-line, so a URL/path wrapped across
      // terminal lines may not be detected as one link (the addon's
      // provider handles wrapped URLs itself).
      const linkProviderDisposable = term.registerLinkProvider({
        provideLinks(bufferLineNumber, callback) {
          const bufferLine = term.buffer.active.getLine(bufferLineNumber - 1);
          if (!bufferLine) {
            callback(undefined);
            return;
          }
          const detected = findLinks(bufferLine.translateToString(true)).filter(
            (link) => link.kind === 'file',
          );
          if (detected.length === 0) {
            callback(undefined);
            return;
          }
          callback(
            detected.map(
              (link): ILink => ({
                range: {
                  // DetectedLink offsets are 0-based [start, end); xterm
                  // start.x is 1-based and end.x is inclusive, i.e. the
                  // 1-based position of the last character equals `end`.
                  start: { x: link.start + 1, y: bufferLineNumber },
                  end: { x: link.end, y: bufferLineNumber },
                },
                text: link.text,
                decorations: { pointerCursor: true, underline: true },
                activate: (event) => {
                  if (!shouldActivateLink(link.text, event, isMac)) return;
                  void openFilePath(id, link.rawPath ?? link.text, link.line);
                },
                hover: (event) => showLinkPopup(event, link.text),
                leave: () => removeLinkPopup(),
              }),
            ),
          );
        },
      });

      record.observer = new ResizeObserver(() => fitAndResize(record));
      record.observer.observe(container);

      connect(id, record, false);
      fitAndResize(record);

      return () => {
        record.destroyed = true;
        if (record.reconnectTimer) clearTimeout(record.reconnectTimer);
        record.observer.disconnect();
        dataDisposable.dispose();
        linkProviderDisposable.dispose();
        removeLinkPopup();
        term.options.linkHandler = null;
        // term.dispose() below also disposes the WebLinksAddon (registered
        // via loadAddon), which disposes its link provider.
        try {
          record.ws?.close();
        } catch {
          // already closed
        }
        term.dispose();
        if (panes.get(id) === record) panes.delete(id);
        // Session ids are never reused, so the cached attachment for a
        // torn-down pane can be dropped without affecting still-live ids
        // (their cached function identity is untouched by this delete).
        attachmentCache.delete(id);
      };
    };
    attachmentCache.set(id, attachment);
    return attachment;
  }

  // Refit the newly visible pane whenever the active tab changes.
  $effect(() => {
    const id = activeId;
    if (!id) return;
    requestAnimationFrame(() => {
      const record = panes.get(id);
      if (record) {
        fitAndResize(record);
        record.term.focus();
      }
    });
  });

  async function refreshList() {
    const list = await listTerminals();
    terminals = list;
    if (activeId === null || !list.some((t) => t.id === activeId)) {
      const first = list.find((t) => t.status === 'running') ?? list[0];
      activeId = first ? first.id : null;
    }
  }

  onMount(async () => {
    try {
      await refreshList();
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  });

  async function spawn() {
    error = '';
    try {
      const created = await createTerminal('', '');
      await refreshList();
      activeId = created.id;
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  // Set by Escape: the input's subsequent onblur must not submit the
  // cancelled rename. Cleared when the next rename starts (and consumed
  // by the blur-commit it suppresses).
  let suppressRenameCommit = false;

  function startRename(info: TerminalInfo) {
    suppressRenameCommit = false;
    editingId = info.id;
    editTitle = info.title;
  }

  function cancelRename() {
    suppressRenameCommit = true;
    editingId = null;
  }

  async function commitRename(id: string) {
    if (suppressRenameCommit) {
      suppressRenameCommit = false;
      return;
    }
    // Blur after Enter (or after Escape) lands here with editingId already
    // cleared by the first commit/cancel: idempotent no-op, no second API
    // call.
    if (editingId !== id) return;
    const title = editTitle.trim();
    editingId = null;
    if (!title) return;
    error = '';
    try {
      const updated = await renameTerminal(id, title);
      terminals = terminals.map((t) => (t.id === id ? updated : t));
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  async function kill(info: TerminalInfo) {
    if (!window.confirm(`Kill terminal "${info.title}" and close its shell?`)) return;
    error = '';
    try {
      await deleteTerminal(info.id);
      attachmentCache.delete(info.id);
      terminals = terminals.filter((t) => t.id !== info.id);
      if (activeId === info.id) {
        activeId = terminals[0]?.id ?? null;
      }
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }
</script>

<div class="tabs-root">
  <div class="tabbar">
    {#each terminals as info (info.id)}
      <div
        class="tab"
        class:active={activeId === info.id}
        class:exited={info.status === 'exited'}
        role="tab"
        tabindex="0"
        title={`${info.cwd} (${info.status})`}
        onclick={() => (activeId = info.id)}
        onkeydown={(e) => {
          if (e.key === 'Enter') activeId = info.id;
        }}
      >
        <span class="dot" class:running={info.status === 'running'}></span>
        {#if editingId === info.id}
          <!-- svelte-ignore a11y_autofocus -->
          <input
            class="rename"
            bind:value={editTitle}
            autofocus
            onclick={(e) => e.stopPropagation()}
            onkeydown={(e) => {
              if (e.key === 'Enter') void commitRename(info.id);
              if (e.key === 'Escape') cancelRename();
            }}
            onblur={() => void commitRename(info.id)}
          />
        {:else}
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <span
            class="label"
            title="Double-click to rename"
            ondblclick={(e) => {
              e.stopPropagation();
              startRename(info);
            }}>{info.title}</span
          >
        {/if}
        <button
          type="button"
          class="close"
          title="Kill and close this terminal"
          onclick={(e) => {
            e.stopPropagation();
            void kill(info);
          }}>×</button
        >
      </div>
    {/each}
    <button type="button" class="spawn" title="New terminal" onclick={() => void spawn()}>+</button>
    {#if terminals.length === 0}
      <span class="muted">No terminals — press + to spawn one.</span>
    {/if}
  </div>
  {#if error}
    <p class="error" role="alert">{error}</p>
  {/if}
  <div class="panes">
    {#each terminals as info (info.id)}
      <div
        class="pane"
        style="display: {activeId === info.id ? 'block' : 'none'}"
        {@attach attachTerminal(info.id)}
      ></div>
    {/each}
  </div>
</div>

<style>
  .tabs-root {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
    background: #111;
  }
  .tabbar {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    padding: 0.35rem 0.45rem;
    border-bottom: 1px solid #333;
    overflow-x: auto;
    flex-wrap: nowrap;
  }
  .tab {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.25rem 0.5rem;
    border: 1px solid #3a3a3a;
    border-radius: 6px 6px 0 0;
    background: #1b1b1b;
    cursor: pointer;
    white-space: nowrap;
    font-size: 0.82rem;
  }
  .tab.active {
    background: #264061;
    border-color: #4a6fa5;
  }
  .tab.exited .label {
    color: #8a8a8a;
    text-decoration: line-through;
  }
  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: #666;
    flex: none;
  }
  .dot.running {
    background: #51cf66;
  }
  .rename {
    width: 9rem;
    font-size: 0.82rem;
    padding: 0.1rem 0.3rem;
    background: #111;
    color: inherit;
    border: 1px solid #666;
    border-radius: 4px;
  }
  .close {
    padding: 0 0.35rem;
    line-height: 1.2;
  }
  .spawn {
    font-size: 1rem;
    padding: 0.1rem 0.55rem;
  }
  .muted {
    color: #9a9a9a;
    font-size: 0.82rem;
  }
  .error {
    color: #ff8787;
    margin: 0;
    padding: 0.35rem 0.55rem;
    font-size: 0.82rem;
  }
  .panes {
    position: relative;
    flex: 1;
    min-height: 0;
  }
  .pane {
    position: absolute;
    inset: 0;
    padding: 0.3rem;
    box-sizing: border-box;
    overflow: hidden;
  }
  .pane :global(.xterm) {
    height: 100%;
  }
  /* Guide hover popup (guide CSS adapted to the dark terminal theme);
     created dynamically per pane, hence :global scoped under .pane. */
  .pane :global(div.xterm-link-popup) {
    position: absolute;
    z-index: 10;
    font-size: small;
    line-break: normal; /* auto doesn't work for WebKit */
    padding: 4px;
    min-width: 15em;
    max-width: 80%;
    border: thin solid;
    border-radius: 6px;
    background: #2b2b3d;
    border-color: #4a6fa5;
    color: #e6e6e6;
    pointer-events: none;
  }
</style>
