import { Terminal, type ILink, type ILinkHandler } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { toast } from 'svelte-sonner';
import {
  ApiError,
  createTerminal,
  deleteTerminal,
  listFiles,
  listTerminals,
  parentPath,
  renameTerminal,
  terminalWsUrl,
  type TerminalInfo,
} from '#lib/api.js';
import { baseName } from '#lib/fileKind.js';
import {
  classifyLinkText,
  findLinks,
  isMacPlatform,
  linkRequiresModifier,
  requiredModifierName,
  resolveFilePath,
  shouldActivateLink,
} from '#lib/links.js';
import { neighbourAfterRemoval, sortTerminalInfos } from '#lib/workspace/terminals.js';
import { SudoPromptDetector } from '#lib/sudoPrompt.js';
import { sudoPasskey } from './sudoPasskey.svelte.js';
import { workbench } from './workbench.svelte.js';

export interface TerminalSession {
  id: string;
  title: string;
  created_at: string;
  cwd: string;
  status: 'running' | 'exited' | string;
  exit_code?: number;
  cols: number;
  rows: number;
  connected: boolean;
  sudoPrompt: boolean;
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function toSession(info: TerminalInfo): TerminalSession {
  return {
    id: info.id,
    title: info.title,
    created_at: info.created_at,
    cwd: info.cwd,
    status: info.status || 'running',
    exit_code: info.exit_code,
    cols: info.cols,
    rows: info.rows,
    connected: false,
    sudoPrompt: false,
  };
}

const PARKING_ID = 'sandboxd-terminal-parking';

class TerminalController {
  readonly id: string;
  readonly root: HTMLDivElement;
  readonly term: Terminal;
  readonly fit: FitAddon;
  host: HTMLElement | null = null;
  private store: TerminalsState;
  private observer: ResizeObserver | null = null;
  private ws: WebSocket | null = null;
  private destroyed = false;
  private exited = false;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private reconnectDelay = 1000;
  private lastCols = 0;
  private lastRows = 0;
  private linkPopup: HTMLDivElement | null = null;
  private promptDetector = new SudoPromptDetector();
  private decoder = new TextDecoder();

  constructor(store: TerminalsState, id: string, host: HTMLElement) {
    this.store = store;
    this.id = id;
    this.root = document.createElement('div');
    this.root.className = 'h-full w-full';
    this.term = new Terminal({
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, 'Liberation Mono', monospace",
      fontSize: 13,
      cursorBlink: true,
      scrollback: 5000,
      theme: {
        background: '#111111',
        foreground: '#e6e6e6',
        cursor: '#e6e6e6',
        selectionBackground: '#3a5a80',
      },
    });
    this.fit = new FitAddon();
    this.term.loadAddon(this.fit);
    this.attachHost(host);
    this.term.open(this.root);

    this.term.onData((data: string) => {
      this.store.setSudoPrompt(this.id, false);
      if (this.ws && this.ws.readyState === WebSocket.OPEN) {
        this.ws.send(new TextEncoder().encode(data));
      }
    });

    this.installLinks();

    this.observer = new ResizeObserver(() => {
      if (this.store.panelVisible && this.store.activeId === this.id) this.fitAndResize();
    });
    this.observer.observe(host);

    if (this.store.panelVisible && !this.store.paused) {
      queueMicrotask(() => {
        if (!this.destroyed && !this.exited && !this.ws && !this.store.paused) this.connect(false);
      });
    }
  }

  attachHost(host: HTMLElement) {
    this.host = host;
    if (this.root.parentElement !== host) host.appendChild(this.root);
  }

  detachHost(host: HTMLElement) {
    if (this.root.parentElement !== host) return;
    const parking = this.store.parkingElement();
    parking.appendChild(this.root);
    this.host = null;
    this.observer?.disconnect();
    this.observer = null;
  }

  // --- xterm link handling (ported from the old TerminalTabs) --------------

  private installLinks() {
    const isMac = isMacPlatform();
    const container = () => this.root;

    const removeLinkPopup = () => {
      this.linkPopup?.remove();
      this.linkPopup = null;
    };
    const showLinkPopup = (event: MouseEvent, text: string) => {
      if (this.destroyed) return;
      removeLinkPopup();
      const el = container();
      const popup = document.createElement('div');
      popup.classList.add('xterm-link-popup', 'xterm-hover');
      popup.textContent = text;
      if (linkRequiresModifier()) {
        popup.appendChild(document.createElement('br'));
        const hint = document.createElement('i');
        hint.textContent = `(${requiredModifierName(isMac)}+Click to open link)`;
        popup.appendChild(hint);
      }
      el.appendChild(popup);
      const rect = el.getBoundingClientRect();
      const mouseX = event.clientX - rect.left;
      const mouseY = event.clientY - rect.top;
      const popupWidth = popup.offsetWidth;
      const popupHeight = popup.offsetHeight;
      let top = mouseY + 25;
      if (top + popupHeight > el.clientHeight - 4) top = mouseY - popupHeight - 12;
      const left = Math.max(4, Math.min(mouseX, Math.max(4, el.clientWidth - popupWidth - 4)));
      top = Math.max(4, Math.min(top, Math.max(4, el.clientHeight - popupHeight - 4)));
      popup.style.left = `${left}px`;
      popup.style.top = `${top}px`;
      this.linkPopup = popup;
    };
    const activate = (event: MouseEvent, text: string) => {
      if (!shouldActivateLink(text, event, isMac)) return;
      const classified = classifyLinkText(text);
      if (classified.kind === 'url') {
        window.open(classified.url, '_blank', 'noopener,noreferrer');
      } else if (classified.kind === 'file') {
        void this.store.openLinkPath(this.id, classified.rawPath, classified.line);
      }
    };

    const handler: ILinkHandler = {
      activate: (event, text) => activate(event, text),
      hover: (event, text) => showLinkPopup(event, text),
      leave: removeLinkPopup,
      allowNonHttpProtocols: true,
    };
    this.term.options.linkHandler = handler;
    this.term.loadAddon(
      new WebLinksAddon((event, uri) => activate(event, uri), {
        hover: (event, text) => showLinkPopup(event, text),
        leave: removeLinkPopup,
      }),
    );
    this.term.registerLinkProvider({
      provideLinks: (bufferLineNumber, callback) => {
        const line = this.term.buffer.active.getLine(bufferLineNumber - 1);
        if (!line) {
          callback(undefined);
          return;
        }
        const detected = findLinks(line.translateToString(true)).filter((l) => l.kind === 'file');
        if (detected.length === 0) {
          callback(undefined);
          return;
        }
        callback(
          detected.map(
            (link): ILink => ({
              range: {
                start: { x: link.start + 1, y: bufferLineNumber },
                end: { x: link.end, y: bufferLineNumber },
              },
              text: link.text,
              decorations: { pointerCursor: true, underline: true },
              activate: (event) => {
                if (!shouldActivateLink(link.text, event, isMac)) return;
                void this.store.openLinkPath(this.id, link.rawPath ?? link.text, link.line);
              },
              hover: (event) => showLinkPopup(event, link.text),
              leave: removeLinkPopup,
            }),
          ),
        );
      },
    });
  }

  // --- Sizing ---------------------------------------------------------------

  fitAndResize() {
    if (this.destroyed || !this.host) return;
    const host = this.host;
    if (host.clientWidth < 50 || host.clientHeight < 50) return;
    try {
      this.fit.fit();
    } catch {
      return;
    }
    const dims = this.fit.proposeDimensions();
    if (!dims || dims.cols < 2 || dims.rows < 2) return;
    if (this.term.cols !== dims.cols || this.term.rows !== dims.rows) {
      this.term.resize(dims.cols, dims.rows);
    }
    if (
      this.ws &&
      this.ws.readyState === WebSocket.OPEN &&
      (dims.cols !== this.lastCols || dims.rows !== this.lastRows)
    ) {
      this.lastCols = dims.cols;
      this.lastRows = dims.rows;
      this.ws.send(JSON.stringify({ type: 'resize', cols: dims.cols, rows: dims.rows }));
    }
  }

  focus() {
    if (!this.destroyed) this.term.focus();
  }

  private observeOutput(text: string) {
    if (this.promptDetector.feed(text)) this.store.setSudoPrompt(this.id, true);
  }

  sendInput(data: string): boolean {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return false;
    this.ws.send(new TextEncoder().encode(data));
    return true;
  }

  // --- WebSocket lifecycle --------------------------------------------------

  connect(isReconnect: boolean) {
    if (this.destroyed || this.exited || this.ws || this.store.paused) return;
    this.promptDetector.reset();
    this.decoder = new TextDecoder();
    this.store.setSudoPrompt(this.id, false);
    if (isReconnect) {
      try {
        this.term.reset();
      } catch {
        // replay still renders
      }
    }
    this.lastCols = 0;
    this.lastRows = 0;
    const ws = new WebSocket(terminalWsUrl(this.id));
    ws.binaryType = 'arraybuffer';
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.reconnectDelay = 1000;
      this.store.markConnected(this.id, true);
      this.fitAndResize();
    };

    ws.onmessage = (event: MessageEvent) => {
      if (typeof event.data === 'string') {
        let control: { type?: string; code?: number } | null = null;
        try {
          control = JSON.parse(event.data) as { type?: string; code?: number };
        } catch {
          control = null;
        }
        if (control?.type === 'exit') {
          const code = control.code ?? 0;
          this.exited = true;
          this.clearReconnect();
          this.term.writeln(`\r\n[process exited with code ${code}]`);
          this.store.markExited(this.id, code);
          return;
        }
        this.term.write(event.data);
        this.observeOutput(event.data);
      } else if (event.data instanceof ArrayBuffer) {
        const bytes = new Uint8Array(event.data);
        this.term.write(bytes);
        this.observeOutput(this.decoder.decode(bytes, { stream: true }));
      } else if (event.data instanceof Blob) {
        void event.data.arrayBuffer().then((buf) => {
          if (!this.destroyed) {
            this.term.write(new Uint8Array(buf));
            this.observeOutput(this.decoder.decode(new Uint8Array(buf), { stream: true }));
          }
        });
      }
    };

    ws.onerror = () => {
      try {
        ws.close();
      } catch {
        // onclose drives reconnect
      }
    };

    ws.onclose = () => {
      if (this.ws === ws) this.ws = null;
      if (this.exited || this.destroyed) return;
      this.store.markConnected(this.id, false);
      this.scheduleReconnect();
    };
  }

  private clearReconnect() {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  private scheduleReconnect() {
    if (this.destroyed || this.exited || this.store.paused || this.reconnectTimer) return;
    const delay = this.reconnectDelay;
    this.reconnectDelay = Math.min(this.reconnectDelay * 2, 10_000);
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.destroyed || this.exited || this.store.paused) return;
      void this.verifyThenReconnect();
    }, delay);
  }

  async verifyThenReconnect() {
    if (this.destroyed || this.exited || this.store.paused) return;
    try {
      const list = await listTerminals();
      if (this.destroyed || this.exited || this.store.paused) return;
      if (!list.some((t) => t.id === this.id)) {
        this.store.removeSession(this.id);
        return;
      }
    } catch (err) {
      // 401 pauses everything via the auth handler; other failures keep
      // the exponential backoff cycle going.
      if (!(err instanceof ApiError && err.status === 401)) this.scheduleReconnect();
      return;
    }
    if (!this.destroyed && !this.exited && !this.ws && !this.store.paused) this.connect(true);
  }

  /** Pause after auth loss: close the socket, keep xterm + timers clean. */
  pause() {
    this.clearReconnect();
    const ws = this.ws;
    this.ws = null;
    if (ws) {
      try {
        ws.close();
      } catch {
        // ignore
      }
    }
    this.store.markConnected(this.id, false);
  }

  /** Resume after re-authentication. */
  resume() {
    if (this.destroyed || this.exited || this.ws || !this.store.panelVisible) return;
    void this.verifyThenReconnect();
  }

  killSocket() {
    this.clearReconnect();
    const ws = this.ws;
    this.ws = null;
    if (ws) {
      try {
        ws.close();
      } catch {
        // ignore
      }
    }
  }

  dispose() {
    this.store.setSudoPrompt(this.id, false);
    this.destroyed = true;
    this.clearReconnect();
    this.killSocket();
    this.observer?.disconnect();
    this.observer = null;
    this.linkPopup?.remove();
    this.linkPopup = null;
    this.term.options.linkHandler = null;
    try {
      this.term.dispose();
    } catch {
      // already disposed
    }
    this.root.remove();
  }
}

class TerminalsState {
  sessions = $state<TerminalSession[]>([]);
  activeId = $state<string | null>(null);
  sudoFillingId = $state<string | null>(null);
  panelVisible = false;
  paused = false;
  loaded = false;

  #controllers = new Map<string, TerminalController>();
  #parking: HTMLDivElement | null = null;

  get activeSession(): TerminalSession | null {
    return this.sessions.find((s) => s.id === this.activeId) ?? null;
  }

  parkingElement(): HTMLDivElement {
    if (this.#parking) return this.#parking;
    let el = document.getElementById(PARKING_ID) as HTMLDivElement | null;
    if (!el) {
      el = document.createElement('div');
      el.id = PARKING_ID;
      el.style.display = 'none';
      document.body.appendChild(el);
    }
    this.#parking = el;
    return el;
  }

  // --- Session list ---------------------------------------------------------

  async load(savedOrder: string[] = [], savedActive: string | null = null) {
    try {
      const list = await listTerminals();
      this.applyList(list, savedOrder, savedActive);
      this.loaded = true;
    } catch (err) {
      if (!(err instanceof ApiError && err.status === 401)) {
        toast.error(`Could not load terminals: ${errorText(err)}`);
      }
    }
  }

  private applyList(list: TerminalInfo[], order: string[], preferredActive: string | null) {
    const sorted = sortTerminalInfos(list, order);
    const existing = new Map(this.sessions.map((s) => [s.id, s] as const));
    const next: TerminalSession[] = [];
    for (const info of sorted) {
      const cur = existing.get(info.id);
      if (cur) {
        // Keep live connected/exited state unless the server says exited.
        cur.cwd = info.cwd || cur.cwd;
        cur.title = info.title || cur.title;
        if (info.status === 'exited') {
          cur.status = 'exited';
          if (info.exit_code !== undefined) cur.exit_code = info.exit_code;
        }
        next.push(cur);
        existing.delete(info.id);
      } else {
        next.push(toSession(info));
      }
    }
    // Remaining local sessions vanished server-side.
    for (const goneId of existing.keys()) this.removeSession(goneId, false);
    this.sessions = next;

    if (this.activeId && !this.sessions.some((s) => s.id === this.activeId)) {
      this.activeId = null;
    }
    if (preferredActive && this.sessions.some((s) => s.id === preferredActive)) {
      this.activeId = preferredActive;
    } else if (!this.activeId) {
      this.activeId =
        this.sessions.find((s) => s.status === 'running')?.id ?? this.sessions[0]?.id ?? null;
    }
  }

  async refreshFromServer() {
    try {
      const list = await listTerminals();
      this.applyList(
        list,
        this.sessions.map((s) => s.id),
        this.activeId,
      );
    } catch {
      // a transient refresh failure keeps the local list
    }
  }

  // --- Hosts / controllers --------------------------------------------------

  claimHost(id: string, host: HTMLElement) {
    const session = this.sessions.find((s) => s.id === id);
    if (!session) return;
    let controller = this.#controllers.get(id);
    if (!controller) {
      controller = new TerminalController(this, id, host);
      this.#controllers.set(id, controller);
    } else {
      controller.attachHost(host);
    }
    if (this.panelVisible && this.activeId === id) {
      requestAnimationFrame(() => {
        controller?.fitAndResize();
        if (this.panelVisible && this.activeId === id) controller?.focus();
      });
    }
  }

  releaseHost(id: string, host: HTMLElement) {
    this.#controllers.get(id)?.detachHost(host);
  }

  setPanelVisible(visible: boolean) {
    this.panelVisible = visible;
    if (!visible) return;
    for (const controller of this.#controllers.values()) {
      if (!this.paused) controller.resume();
    }
    requestAnimationFrame(() => this.fitActive());
  }

  setActive(id: string) {
    if (!this.sessions.some((s) => s.id === id)) return;
    this.activeId = id;
    if (this.panelVisible) {
      requestAnimationFrame(() => {
        this.fitActive();
        this.focusActive();
      });
    }
  }

  selectNeighbourAfter(id: string): string | null {
    return neighbourAfterRemoval(
      this.sessions.map((s) => s.id),
      id,
    );
  }

  fitActive() {
    if (!this.panelVisible || !this.activeId) return;
    this.#controllers.get(this.activeId)?.fitAndResize();
  }

  focusActive() {
    if (!this.panelVisible || !this.activeId) return;
    this.#controllers.get(this.activeId)?.focus();
  }

  isActive(id: string) {
    return this.activeId === id;
  }

  // --- Mutations ------------------------------------------------------------

  async create(cwd = '', title = ''): Promise<boolean> {
    try {
      const info = await createTerminal(title, cwd);
      const session = toSession(info);
      this.sessions.push(session);
      this.activeId = session.id;
      if (this.panelVisible) {
        requestAnimationFrame(() => {
          this.fitActive();
          this.focusActive();
        });
      }
      return true;
    } catch (err) {
      toast.error(`Could not start terminal: ${errorText(err)}`);
      return false;
    }
  }

  async rename(id: string, title: string): Promise<boolean> {
    const trimmed = title.trim();
    if (!trimmed) return false;
    try {
      const updated = await renameTerminal(id, trimmed);
      const session = this.sessions.find((s) => s.id === id);
      if (session) session.title = updated.title || trimmed;
      return true;
    } catch (err) {
      toast.error(`Could not rename terminal: ${errorText(err)}`);
      return false;
    }
  }

  async kill(id: string): Promise<boolean> {
    try {
      try {
        await deleteTerminal(id);
      } catch (err) {
        if (!(err instanceof ApiError && err.status === 404)) throw err;
      }
    } catch (err) {
      toast.error(`Could not close terminal: ${errorText(err)}`);
      return false;
    }
    this.removeSession(id);
    return true;
  }

  /** Also used when a terminal vanished server-side. */
  removeSession(id: string, selectNeighbour = true) {
    const session = this.sessions.find((s) => s.id === id);
    if (!session) return;
    const wasActive = this.activeId === id;
    const neighbour = wasActive ? this.selectNeighbourAfter(id) : null;
    this.#controllers.get(id)?.dispose();
    this.#controllers.delete(id);
    this.sessions = this.sessions.filter((s) => s.id !== id);
    if (wasActive) {
      this.activeId = selectNeighbour
        ? (neighbour ?? this.sessions[0]?.id ?? null)
        : (this.sessions[0]?.id ?? null);
      if (this.activeId && this.panelVisible) {
        requestAnimationFrame(() => {
          this.fitActive();
          this.focusActive();
        });
      }
    }
  }

  markConnected(id: string, connected: boolean) {
    const session = this.sessions.find((s) => s.id === id);
    if (session) session.connected = connected;
  }

  markExited(id: string, code: number) {
    const session = this.sessions.find((s) => s.id === id);
    if (!session) return;
    session.status = 'exited';
    session.exit_code = code;
    session.connected = false;
    session.sudoPrompt = false;
  }

  setSudoPrompt(id: string, pending: boolean) {
    const session = this.sessions.find((s) => s.id === id);
    if (session && session.sudoPrompt !== pending) session.sudoPrompt = pending;
  }

  async fillSudoPassword(id: string): Promise<boolean> {
    if (this.sudoFillingId) return false;
    const controller = this.#controllers.get(id);
    const session = this.sessions.find((s) => s.id === id);
    if (!controller || !session) return false;
    if (!sudoPasskey.configured) {
      toast.error('No sudo password saved in this browser. Set it up in Settings → Sudo password.');
      return false;
    }
    this.sudoFillingId = id;
    try {
      const password = await sudoPasskey.unlock();
      // The user may have answered the prompt manually while the passkey dialog was open.
      if (!session.sudoPrompt) return false;
      if (!controller.sendInput(password + '\r')) {
        toast.error('Terminal is not connected.');
        return false;
      }
      this.setSudoPrompt(id, false);
      controller.focus();
      return true;
    } catch (err) {
      toast.error(errorText(err));
      return false;
    } finally {
      this.sudoFillingId = null;
    }
  }

  // --- Terminal file/URL links ---------------------------------------------

  async openLinkPath(sessionId: string, rawPath: string | undefined, line?: number) {
    if (!rawPath) return;
    // Refresh first: the cached session list holds the shell's start
    // directory, so relative paths printed after `cd` need current cwd.
    try {
      const list = await listTerminals();
      const info = list.find((t) => t.id === sessionId);
      if (info) {
        const session = this.sessions.find((s) => s.id === sessionId);
        if (session) session.cwd = info.cwd || session.cwd;
      }
    } catch {
      // fall back to cached cwd
    }
    const cwd = this.sessions.find((s) => s.id === sessionId)?.cwd ?? '';
    const resolved = resolveFilePath(cwd, rawPath);
    const name = baseName(resolved);
    if (!name) return;
    try {
      const listing = await listFiles(parentPath(resolved));
      if (!listing.entries.some((e) => e.name === name && !e.is_dir)) return;
    } catch {
      return;
    }
    workbench.openFile(resolved, { line, focus: true });
  }

  // --- Auth pause/resume ----------------------------------------------------

  pause() {
    this.paused = true;
    for (const controller of this.#controllers.values()) controller.pause();
  }

  resume() {
    if (!this.paused) return;
    this.paused = false;
    if (this.panelVisible) {
      for (const controller of this.#controllers.values()) controller.resume();
    }
  }

  detachAll() {
    for (const controller of this.#controllers.values()) controller.killSocket();
  }

  reset() {
    for (const controller of this.#controllers.values()) controller.dispose();
    this.#controllers.clear();
    this.sessions = [];
    this.activeId = null;
    this.sudoFillingId = null;
    this.panelVisible = false;
    this.paused = false;
    this.loaded = false;
  }

  activeOrder(): string[] {
    return this.sessions.map((s) => s.id);
  }
}

export const terminals = new TerminalsState();
