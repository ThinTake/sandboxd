import { createRawSnippet, mount, unmount, type Snippet } from 'svelte';
import { SvelteMap } from 'svelte/reactivity';
import {
  cloneConfig,
  findTabGroup,
  removeView,
  validateConfig,
  type Id,
  type LayoutConfig,
  type TabGroupConfig,
  type View,
} from 'horizon-layout';
import * as monaco from 'monaco-editor/editor/editor.api';
import {
  ApiError,
  downloadFile,
  getGitDiff,
  listFiles,
  parentPath,
  readFile,
  writeFile,
} from '#lib/api.js';
import {
  baseName,
  classifyFile,
  initialLoadPlan,
  isMarkdownPath,
  isPathUnderDir,
  languageForPath,
  mimeForPath,
  retargetPathOnRename,
  type FileKind,
} from '#lib/fileKind.js';
import {
  LAYOUT_OPTIONS,
  addView,
  closeTargets,
  firstActiveViewId,
  firstTabGroup,
  flattenViewIds,
  orderPinnedTabs,
  sanitizeLayout,
  splitWithView,
  type SplitSide,
  type TabCloseScope,
} from '#lib/workspace/layout.js';
import { newId } from '#lib/workspace/ids.js';
import { clearAllEditorViewStates, clearEditorViewState } from './editorViewState.js';
import FileView from '#lib/components/workbench/FileView.svelte';
import type { PersistedWorkspace } from './persistence.js';
import { preferences } from './preferences.svelte.js';

export interface GitDiffDoc {
  relPath: string;
  origPath: string;
  staged: boolean;
  commit: string;
  original: string;
  modified: string;
  binary: boolean;
}

export interface FileDocument {
  id: string;
  path: string;
  name: string;
  kind: FileKind | 'git-diff';
  diff: GitDiffDoc | null;
  status: 'loading' | 'ready' | 'error';
  error: string;
  oversized: boolean;
  dirty: boolean;
  saving: boolean;
  saveError: string;
  previewUrl: string | null;
  size: number;
  modTime: string;
  permissions: string;
  original: string;
  loadId: number;
  /** Bumped on every model change so rendered previews can recompute. */
  revision: number;
  /** True when the file changed on disk while this document has unsaved edits. */
  externalChange: boolean;
  externalModTime: string;
  externalSize: number;
  externalError: string;
}

export interface TabView {
  id: string;
  docId: string;
  preview?: boolean;
  /** Single-click preview tab: replaceable until promoted (double-click/edit). */
  temporary?: boolean;
  /** Pinned tab: stays at the start of its group and survives bulk closes. */
  pinned?: boolean;
}

export interface RevealRequest {
  line?: number;
  focus: boolean;
  nonce: number;
}

interface ViewState {
  line?: number;
  focus: boolean;
  nonce: number;
}

const noopSnippet = (() => {}) as unknown as Snippet;
const EMPTY_VIEW: View = { title: '', snippet: noopSnippet };

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

class WorkbenchState {
  docs = $state<Record<string, FileDocument>>({});
  tabViews = $state<Record<string, TabView>>({});
  config = $state<LayoutConfig>({});
  focusedViewId = $state<string | null>(null);
  reveals = $state<Record<string, RevealRequest>>({});
  pendingClose = $state<{ viewId: string; docId: string } | null>(null);
  restored = $state(false);

  readonly views = new SvelteMap<Id, View>();

  activeDocPath = $derived.by(() => {
    const view = this.focusedViewId ? this.tabViews[this.focusedViewId] : undefined;
    if (!view) return null;
    return this.docs[view.docId]?.path ?? null;
  });

  readableCount = $derived(Object.keys(this.docs).length);

  #models = new Map<string, monaco.editor.ITextModel>();
  #contentSnippets = new Map<string, Snippet>();
  #closeSnippets = new Map<string, Snippet<[Id]>>();
  #closeButtons = new Map<string, Element>();
  #nextLoadId = 1;
  #revealNonce = 0;
  #saving = new Map<string, Promise<boolean>>();
  #syncingModels = new Set<string>();
  #checkingExternal = false;
  #pendingCloseRest: string[] = [];

  getModel(docId: string): monaco.editor.ITextModel | null {
    return this.#models.get(docId) ?? null;
  }

  docForView(viewId: string): FileDocument | null {
    const view = this.tabViews[viewId];
    return view ? (this.docs[view.docId] ?? null) : null;
  }

  docByPath(path: string): FileDocument | undefined {
    return Object.values(this.docs).find((d) => d.path === path);
  }

  viewsForDoc(docId: string): string[] {
    return Object.values(this.tabViews)
      .filter((v) => v.docId === docId)
      .map((v) => v.id);
  }

  // --- Horizon view descriptors -------------------------------------------

  #titleFor(doc: FileDocument, preview = false): string {
    if (preview) return `${doc.name} Preview`;
    return `${doc.dirty ? '● ' : ''}${doc.name}`;
  }

  #contentSnippet(viewId: string): Snippet {
    let snippet = this.#contentSnippets.get(viewId);
    if (snippet) return snippet;
    snippet = createRawSnippet(() => ({
      render: () => '<div class="flex h-full min-h-0 w-full flex-col"></div>',
      setup: (element) => {
        const instance = mount(FileView, { target: element, props: { viewId } });
        return () => unmount(instance);
      },
    }));
    this.#contentSnippets.set(viewId, snippet);
    return snippet;
  }

  #closeSnippet(viewId: string): Snippet<[Id]> {
    let snippet = this.#closeSnippets.get(viewId);
    if (snippet) return snippet;
    snippet = createRawSnippet<[Id]>(() => {
      const escapeAttr = (text: string) =>
        text.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
      const label = () => {
        const doc = this.docForView(viewId);
        const name = doc?.name ?? 'tab';
        return this.tabViews[viewId]?.preview ? `Close ${name} Preview` : `Close ${name}`;
      };
      return {
        render: () => {
          const text = escapeAttr(label());
          const view = this.tabViews[viewId];
          const cls = [
            'tab-close-btn',
            view?.temporary ? 'is-preview' : '',
            view?.pinned ? 'is-pinned' : '',
          ]
            .filter(Boolean)
            .join(' ');
          return (
            `<button type="button" class="${cls}" title="${text}" aria-label="${text}">` +
            '<svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8"/></svg>' +
            '</button>'
          );
        },
        setup: (element) => {
          this.#closeButtons.set(viewId, element);
          const onClick = (event: Event) => {
            event.preventDefault();
            event.stopPropagation();
            this.tryCloseView(viewId);
          };
          element.addEventListener('click', onClick);
          return () => {
            element.removeEventListener('click', onClick);
            if (this.#closeButtons.get(viewId) === element) this.#closeButtons.delete(viewId);
          };
        },
      };
    });
    this.#closeSnippets.set(viewId, snippet);
    return snippet;
  }

  #syncCloseLabel(viewId: string, doc: FileDocument) {
    const element = this.#closeButtons.get(viewId);
    if (!element) return;
    const label = this.tabViews[viewId]?.preview
      ? `Close ${doc.name} Preview`
      : `Close ${doc.name}`;
    element.setAttribute('title', label);
    element.setAttribute('aria-label', label);
    // Marks single-click preview tabs so CSS can italicize the tab title
    // (horizon-layout gives tabs no per-view class hook).
    element.classList.toggle('is-preview', !!this.tabViews[viewId]?.temporary);
    element.classList.toggle('is-pinned', !!this.tabViews[viewId]?.pinned);
  }

  #installView(viewId: string, doc: FileDocument) {
    const close = this.#closeSnippet(viewId);
    this.views.set(viewId, {
      title: this.#titleFor(doc, !!this.tabViews[viewId]?.preview),
      snippet: this.#contentSnippet(viewId),
      tabControls: [close],
    });
    this.#syncCloseLabel(viewId, doc);
  }

  refreshViews(docId: string) {
    const doc = this.docs[docId];
    if (!doc) return;
    for (const viewId of this.viewsForDoc(docId)) {
      const existing = this.views.get(viewId);
      if (!existing) continue;
      const title = this.#titleFor(doc, !!this.tabViews[viewId]?.preview);
      this.views.set(viewId, { ...existing, title });
      this.#syncCloseLabel(viewId, doc);
    }
  }

  // --- Layout validation / commits ----------------------------------------

  #cloneConfig(): LayoutConfig {
    const candidate = cloneConfig($state.snapshot(this.config));
    candidate.floating = undefined;
    candidate.popouts = undefined;
    return candidate;
  }

  #validate(candidate: LayoutConfig, extraIds: string[] = []): boolean {
    const probe = new SvelteMap<Id, View>(this.views);
    for (const id of extraIds) probe.set(id, EMPTY_VIEW);
    try {
      validateConfig(candidate, probe, LAYOUT_OPTIONS);
      return true;
    } catch (err) {
      console.error('sandboxd: invalid editor layout:', errorText(err));
      return false;
    }
  }

  // --- Documents ------------------------------------------------------------

  #createDocRecord(path: string): FileDocument {
    const id = newId('doc');
    const doc: FileDocument = {
      id,
      path,
      name: baseName(path),
      kind: classifyFile(path, false),
      diff: null,
      status: 'loading',
      error: '',
      oversized: false,
      dirty: false,
      saving: false,
      saveError: '',
      previewUrl: null,
      size: 0,
      modTime: '',
      permissions: '',
      original: '',
      loadId: 0,
      revision: 0,
      externalChange: false,
      externalModTime: '',
      externalSize: 0,
      externalError: '',
    };
    this.docs[id] = doc;
    return this.docs[id];
  }

  #ensureModel(docId: string, path: string, content: string) {
    const old = this.#models.get(docId);
    if (old) old.dispose();
    const model = monaco.editor.createModel(
      content,
      languageForPath(path),
      monaco.Uri.parse(`inmemory://sandboxd/${encodeURIComponent(docId)}`),
    );
    this.#models.set(docId, model);
    const initial = this.docs[docId];
    if (initial) initial.revision += 1;
    model.onDidChangeContent(() => {
      const doc = this.docs[docId];
      if (!doc) return;
      doc.revision += 1;
      // External disk reloads must not pin single-click preview tabs.
      let pinned = false;
      if (!this.#syncingModels.has(docId)) {
        for (const viewId of this.viewsForDoc(docId)) {
          const view = this.tabViews[viewId];
          if (view?.temporary) {
            view.temporary = false;
            pinned = true;
          }
        }
      }
      const dirty = model.getValue() !== doc.original;
      if (doc.dirty !== dirty) {
        doc.dirty = dirty;
        this.refreshViews(docId);
      } else if (pinned) {
        this.refreshViews(docId);
      }
    });
  }

  #applyDiskContent(docId: string, data: { content: string; binary: boolean; size: number; mod_time: string; permissions: string }) {
    const doc = this.docs[docId];
    if (!doc) return;
    const kind = classifyFile(doc.path, data.binary);
    doc.original = kind === 'edit' ? data.content : '';
    doc.kind = kind;
    doc.size = data.size;
    doc.modTime = data.mod_time;
    doc.permissions = data.permissions;
    doc.dirty = false;
    doc.externalChange = false;
    doc.externalModTime = '';
    doc.externalSize = 0;
    doc.externalError = '';
    if (kind === 'edit') {
      const model = this.#models.get(docId);
      if (!model) {
        this.#ensureModel(docId, doc.path, data.content);
      } else {
        this.#syncingModels.add(docId);
        try {
          if (model.getValue() !== data.content) model.setValue(data.content);
        } finally {
          this.#syncingModels.delete(docId);
        }
      }
      const liveModel = this.#models.get(docId);
      if (liveModel) {
        // Monaco canonicalizes line endings; compare future edits against its value.
        doc.original = liveModel.getValue();
        doc.dirty = false;
      }
    } else {
      const model = this.#models.get(docId);
      if (model) {
        model.dispose();
        this.#models.delete(docId);
      }
    }
    this.refreshViews(docId);
  }

  /** Poll metadata for open text documents; auto-reload clean files and flag dirty ones. */
  async checkExternalChanges(): Promise<void> {
    if (this.#checkingExternal) return;
    const targets = Object.values(this.docs).filter(
      (d) => d.kind === 'edit' && d.status === 'ready' && !d.saving,
    );
    if (targets.length === 0) return;
    this.#checkingExternal = true;
    try {
      const byDir = new Map<string, FileDocument[]>();
      for (const doc of targets) {
        const dir = parentPath(doc.path);
        const list = byDir.get(dir);
        if (list) list.push(doc);
        else byDir.set(dir, [doc]);
      }
      await Promise.all(
        [...byDir].map(async ([dir, docs]) => {
          let listing;
          try {
            listing = await listFiles(dir);
          } catch {
            return;
          }
          const entries = new Map(listing.entries.map((e) => [e.name, e]));
          for (const snapshot of docs) {
            const entry = entries.get(baseName(snapshot.path));
            if (!entry) continue;
            const doc = this.docs[snapshot.id];
            if (!doc || doc.kind !== 'edit' || doc.status !== 'ready' || doc.saving) continue;
            if (doc.modTime === entry.mod_time && doc.size === entry.size) continue;
            if (doc.dirty) {
              doc.externalChange = true;
              doc.externalError = '';
              doc.externalModTime = entry.mod_time;
              doc.externalSize = entry.size;
              continue;
            }
            try {
              const data = await readFile(doc.path);
              const latest = this.docs[snapshot.id];
              if (!latest || latest.kind !== 'edit' || latest.status !== 'ready') continue;
              if (latest.dirty) {
                latest.externalChange = true;
                latest.externalError = '';
                latest.externalModTime = entry.mod_time;
                latest.externalSize = entry.size;
                continue;
              }
              this.#applyDiskContent(snapshot.id, data);
            } catch (err) {
              const latest = this.docs[snapshot.id];
              if (!latest) continue;
              latest.externalChange = true;
              latest.externalError = `Could not reload from disk: ${errorText(err)}`;
            }
          }
        }),
      );
    } finally {
      this.#checkingExternal = false;
    }
  }

  async reloadExternalChange(docId: string): Promise<void> {
    const doc = this.docs[docId];
    if (!doc || doc.kind !== 'edit') return;
    doc.externalError = '';
    try {
      const data = await readFile(doc.path);
      const latest = this.docs[docId];
      if (!latest || latest.kind !== 'edit') return;
      this.#applyDiskContent(docId, data);
    } catch (err) {
      const latest = this.docs[docId];
      if (latest) latest.externalError = `Could not reload from disk: ${errorText(err)}`;
    }
  }

  keepLocalChanges(docId: string) {
    const doc = this.docs[docId];
    if (!doc) return;
    doc.modTime = doc.externalModTime;
    doc.size = doc.externalSize;
    doc.externalChange = false;
    doc.externalError = '';
    doc.externalModTime = '';
    doc.externalSize = 0;
  }

  async #enrich(docId: string, loadId: number, path: string, includeSize: boolean) {
    try {
      const listing = await listFiles(parentPath(path));
      const doc = this.docs[docId];
      if (!doc || doc.loadId !== loadId) return;
      const entry = listing.entries.find((e) => e.name === baseName(path));
      if (!entry) return;
      if (includeSize) doc.size = entry.size;
      doc.modTime = entry.mod_time;
      doc.permissions = entry.permissions;
    } catch {
      // Metadata enrichment is best-effort; previews/info still render.
    }
  }

  async loadDocument(docId: string): Promise<void> {
    const doc = this.docs[docId];
    if (!doc) return;
    const loadId = this.#nextLoadId++;
    doc.loadId = loadId;
    doc.status = 'loading';
    doc.error = '';
    doc.oversized = false;
    const requested = doc.path;
    const current = () => {
      const d = this.docs[docId];
      return d && d.loadId === loadId ? d : null;
    };

    if (doc.kind === 'git-diff' && doc.diff) {
      const relPath = doc.diff.relPath;
      const staged = doc.diff.staged;
      const origPath = doc.diff.origPath;
      const commit = doc.diff.commit;
      try {
        const data = await getGitDiff(relPath, staged, origPath, commit);
        const cur = current();
        if (!cur || !cur.diff) return;
        cur.diff = {
          ...cur.diff,
          original: data.original,
          modified: data.modified,
          binary: data.binary,
        };
        cur.status = 'ready';
        this.refreshViews(docId);
      } catch (err) {
        const cur = current();
        if (!cur) return;
        cur.status = 'error';
        cur.error = errorText(err);
      }
      return;
    }

    if (initialLoadPlan(requested) === 'preview') {
      doc.kind = classifyFile(requested, false);
      const enrichment = this.#enrich(docId, loadId, requested, false);
      try {
        const blob = await downloadFile(requested);
        const cur = current();
        if (!cur) return;
        const typed = new Blob([await blob.arrayBuffer()], { type: mimeForPath(requested) });
        if (!current()) return;
        if (cur.previewUrl) URL.revokeObjectURL(cur.previewUrl);
        cur.previewUrl = URL.createObjectURL(typed);
        cur.size = blob.size;
        cur.status = 'ready';
        await enrichment;
      } catch (err) {
        await enrichment;
        const cur = current();
        if (cur) {
          cur.status = 'error';
          cur.error = errorText(err);
        }
      }
      return;
    }

    try {
      const data = await readFile(requested);
      const cur = current();
      if (!cur) return;
      cur.kind = classifyFile(requested, data.binary);
      cur.size = data.size;
      cur.modTime = data.mod_time;
      cur.permissions = data.permissions;
      if (cur.kind === 'edit') {
        cur.original = data.content;
        this.#ensureModel(docId, requested, data.content);
        cur.status = 'ready';
        const live = current();
        if (live) live.dirty = false;
        this.refreshViews(docId);
      } else {
        cur.status = 'ready';
        this.refreshViews(docId);
      }
    } catch (err) {
      const cur = current();
      if (!cur) return;
      if (err instanceof ApiError && initialLoadPlan(requested, err.status) === 'info-on-413') {
        cur.kind = 'info';
        cur.oversized = true;
        cur.error = '';
        await this.#enrich(docId, loadId, requested, true);
        const latest = current();
        if (!latest) return;
        latest.status = 'ready';
        this.refreshViews(docId);
      } else {
        cur.status = 'error';
        cur.error = errorText(err);
      }
    }
  }

  async reloadDocument(docId: string): Promise<void> {
    const doc = this.docs[docId];
    if (!doc) return;
    if (doc.previewUrl) {
      URL.revokeObjectURL(doc.previewUrl);
      doc.previewUrl = null;
    }
    await this.loadDocument(docId);
  }

  async saveDocument(docId: string): Promise<boolean> {
    const existing = this.#saving.get(docId);
    if (existing) return existing;
    const doc = this.docs[docId];
    const model = this.#models.get(docId);
    if (!doc || !model || doc.kind !== 'edit') return true;

    const run = (async () => {
      const content = model.getValue();
      doc.saving = true;
      doc.saveError = '';
      try {
        const result = await writeFile(doc.path, content);
        const cur = this.docs[docId];
        if (!cur) return true;
        cur.original = content;
        cur.dirty = model.getValue() !== cur.original;
        if (result) {
          cur.size = result.size;
          cur.modTime = result.mod_time;
          cur.permissions = result.permissions;
        }
        cur.externalChange = false;
        cur.externalModTime = '';
        cur.externalSize = 0;
        cur.externalError = '';
        this.refreshViews(docId);
        return true;
      } catch (err) {
        doc.saveError = errorText(err);
        return false;
      } finally {
        const cur = this.docs[docId];
        if (cur) cur.saving = false;
      }
    })();
    this.#saving.set(docId, run);
    try {
      return await run;
    } finally {
      this.#saving.delete(docId);
    }
  }

  // --- Opening / activating / splitting -----------------------------------

  #reveal(viewId: string, line: number | undefined, focus: boolean) {
    this.#revealNonce += 1;
    this.reveals = {
      ...this.reveals,
      [viewId]: { line, focus, nonce: this.#revealNonce },
    };
  }

  clearReveal(viewId: string, nonce: number) {
    const current = this.reveals[viewId];
    if (!current || current.nonce !== nonce) return;
    const next = { ...this.reveals };
    delete next[viewId];
    this.reveals = next;
  }

  #insertSplit(
    candidate: LayoutConfig,
    viewId: string,
    side: SplitSide,
    sourceViewId?: string | null,
  ): boolean {
    const source =
      sourceViewId && findTabGroup(candidate, sourceViewId)
        ? sourceViewId
        : this.focusedViewId && findTabGroup(candidate, this.focusedViewId)
          ? this.focusedViewId
          : firstActiveViewId(candidate);
    return !!source && splitWithView(candidate, source, viewId, side);
  }

  #createView(
    docId: string,
    side: SplitSide | null,
    opts: { preview?: boolean; temporary?: boolean; sourceViewId?: string | null } = {},
  ): string | null {
    const doc = this.docs[docId];
    if (!doc) return null;
    const viewId = newId('view');
    const preferredTab = opts.sourceViewId ?? this.focusedViewId;

    let candidate = this.#cloneConfig();
    let splitApplied = side ? this.#insertSplit(candidate, viewId, side, opts.sourceViewId) : false;
    if (!splitApplied) addView(candidate, viewId, preferredTab);
    if (!this.#validate(candidate, [viewId])) {
      if (!splitApplied) return null;
      // The pane was too narrow/depleted for another split: fall back to a tab.
      candidate = this.#cloneConfig();
      addView(candidate, viewId, preferredTab);
      splitApplied = false;
      if (!this.#validate(candidate, [viewId])) return null;
    }

    this.tabViews[viewId] = {
      id: viewId,
      docId,
      ...(opts.preview ? { preview: true } : {}),
      ...(opts.temporary && !opts.preview ? { temporary: true } : {}),
    };
    this.#installView(viewId, doc);
    this.config = candidate;
    this.focusedViewId = viewId;
    return viewId;
  }

  #activateView(viewId: string): boolean {
    const group = findTabGroup(this.config, viewId);
    if (!group) return false;
    const index = (group as TabGroupConfig).tabs.indexOf(viewId);
    if (index >= 0) (group as TabGroupConfig).activeTabIndex = index;
    this.focusedViewId = viewId;
    return true;
  }

  /**
   * Open a path in the editor. Reuses an existing document + view unless
   * `side` asks for another view of the same document in a new split.
   */
  openFile(
    path: string,
    opts: {
      line?: number;
      focus?: boolean;
      side?: boolean | SplitSide;
      /** Double-click / explicit open: pin an existing preview tab. */
      pin?: boolean;
      /** Single-click open: replaceable preview tab until pinned or edited. */
      temporary?: boolean;
    } = {},
  ): string | null {
    // Explicit persistent opens (no flags, or pin:true) win over temporary.
    const temporaryRequest = opts.temporary === true && opts.pin !== true;
    // Markdown files can open directly in a rendered preview by preference.
    const preferPreview = isMarkdownPath(path) && preferences.markdownOpenMode === 'preview';
    const existing = this.docByPath(path);
    if (existing) {
      if (opts.side) {
        const viewId = this.#createView(existing.id, opts.side === true ? 'right' : opts.side, {
          preview: preferPreview,
        });
        if (viewId && (opts.line !== undefined || opts.focus)) {
          this.#reveal(viewId, opts.line, opts.focus ?? true);
        }
        return viewId;
      }
      const views = this.viewsForDoc(existing.id);
      if (preferPreview) {
        const previewViews = views.filter((id) => this.tabViews[id]?.preview);
        const previewId =
          (this.focusedViewId && previewViews.includes(this.focusedViewId)
            ? this.focusedViewId
            : null) ?? previewViews[0];
        if (previewId) {
          this.#activateView(previewId);
          if (opts.line !== undefined || opts.focus) {
            this.#reveal(previewId, opts.line, opts.focus ?? true);
          }
          return previewId;
        }
        const created = this.#createView(existing.id, null, { preview: true });
        if (created && (opts.line !== undefined || opts.focus)) {
          this.#reveal(created, opts.line, opts.focus ?? true);
        }
        return created;
      }
      const editViews = views.filter((id) => !this.tabViews[id]?.preview);
      const viewId =
        (this.focusedViewId && editViews.includes(this.focusedViewId) ? this.focusedViewId : null) ??
        editViews[0];
      if (!viewId) {
        const created = temporaryRequest
          ? this.#createTemporaryView(existing, this.focusedViewId, null)
          : this.#createView(existing.id, null);
        if (created && (opts.line !== undefined || opts.focus)) {
          this.#reveal(created, opts.line, opts.focus ?? true);
        }
        return created;
      }
      this.#activateView(viewId);
      if (!temporaryRequest) this.pinView(viewId);
      if (opts.line !== undefined || opts.focus) {
        this.#reveal(viewId, opts.line, opts.focus ?? true);
      }
      return viewId;
    }

    const doc = this.#createDocRecord(path);
    const side = opts.side ? (opts.side === true ? 'right' : opts.side) : null;
    const viewId = preferPreview
      ? this.#createView(doc.id, side, { preview: true })
      : temporaryRequest && !side
        ? this.#createTemporaryView(doc, this.focusedViewId, null)
        : this.#createView(doc.id, side, { temporary: temporaryRequest });
    if (!viewId) {
      this.#disposeDoc(doc.id);
      return null;
    }
    if (opts.line !== undefined || opts.focus) {
      this.#reveal(viewId, opts.line, opts.focus ?? true);
    }
    void this.loadDocument(doc.id);
    return viewId;
  }

  /** Open (or focus and refresh) a working-tree, staged, or commit diff for a git path. */
  openGitDiff(relPath: string, staged: boolean, origPath = '', commit = ''): string | null {
    const existing = Object.values(this.docs).find(
      (d) =>
        d.kind === 'git-diff' &&
        d.diff?.relPath === relPath &&
        d.diff.staged === staged &&
        d.diff.commit === commit,
    );
    if (existing) {
      const views = this.viewsForDoc(existing.id);
      const viewId =
        (this.focusedViewId && views.includes(this.focusedViewId) ? this.focusedViewId : null) ??
        views[0];
      if (viewId) {
        this.#activateView(viewId);
        void this.loadDocument(existing.id);
        return viewId;
      }
    }
    const key = commit ? `commit:${commit}` : staged ? 'staged' : 'worktree';
    const doc = this.#createDocRecord(`git-diff:${key}:${relPath}`);
    doc.kind = 'git-diff';
    doc.name = commit
      ? `${baseName(relPath)} (${commit.slice(0, 7)})`
      : `${baseName(relPath)} (${staged ? 'Staged' : 'Changes'})`;
    doc.diff = { relPath, origPath, staged, commit, original: '', modified: '', binary: false };
    const viewId = this.#createView(doc.id, null);
    if (!viewId) {
      this.#disposeDoc(doc.id);
      return null;
    }
    void this.loadDocument(doc.id);
    return viewId;
  }

  reloadGitDiffs() {
    for (const doc of Object.values(this.docs)) {
      if (doc.kind === 'git-diff') void this.loadDocument(doc.id);
    }
  }

  /** Promote an unpinned single-click preview tab so it stops being replaceable. */
  pinView(viewId: string) {
    const view = this.tabViews[viewId];
    if (!view?.temporary) return;
    view.temporary = false;
    const doc = this.docs[view.docId];
    if (doc) this.refreshViews(doc.id);
  }

  /** Pin/unpin a tab: pinned tabs sit at the left and survive bulk closes. */
  setPinned(viewId: string, pinned: boolean) {
    const view = this.tabViews[viewId];
    if (!view) return;
    if (pinned) {
      view.pinned = true;
      view.temporary = false;
    } else {
      if (!view.pinned) return;
      delete view.pinned;
    }
    const doc = this.docs[view.docId];
    if (doc) this.refreshViews(doc.id);
    this.normalizePinnedTabs();
  }

  normalizePinnedTabs() {
    const candidate = this.#cloneConfig();
    if (
      orderPinnedTabs(candidate, (id) => !!this.tabViews[id]?.pinned) &&
      this.#validate(candidate)
    ) {
      this.config = candidate;
    }
  }

  /**
   * Find a replaceable preview tab in the target group (active tab first,
   * then the first temporary tab). Markdown preview views and dirty docs
   * are never candidates.
   */
  #replaceableTempView(preferredTab: string | null): string | null {
    const group =
      (preferredTab ? findTabGroup(this.config, preferredTab) : undefined) ??
      firstTabGroup(this.config.root);
    if (!group) return null;
    const ids = [...group.tabs];
    const activeId = ids[group.activeTabIndex];
    if (activeId) {
      const i = ids.indexOf(activeId);
      if (i > 0) ids.splice(i, 1);
      ids.unshift(activeId);
    }
    for (const id of ids) {
      const view = this.tabViews[id];
      if (!view?.temporary || view.preview) continue;
      const doc = this.docs[view.docId];
      if (doc?.dirty) continue;
      return id;
    }
    return null;
  }

  /**
   * Open a document as an unpinned preview tab. If the target group already
   * has a temporary tab, it is replaced in place (same tab position) and its
   * document is disposed when no other view uses it.
   */
  #createTemporaryView(
    doc: FileDocument,
    preferredTab: string | null,
    side: SplitSide | null,
  ): string | null {
    if (side) return this.#createView(doc.id, side, { temporary: true, sourceViewId: preferredTab });
    const oldViewId = this.#replaceableTempView(preferredTab);
    if (!oldViewId) {
      return this.#createView(doc.id, null, { temporary: true, sourceViewId: preferredTab });
    }
    const oldView = this.tabViews[oldViewId];
    const newViewId = newId('view');
    const candidate = this.#cloneConfig();
    const group = findTabGroup(candidate, oldViewId);
    if (!group) return this.#createView(doc.id, null, { temporary: true, sourceViewId: preferredTab });
    const index = group.tabs.indexOf(oldViewId);
    group.tabs[index] = newViewId;
    group.activeTabIndex = index;
    if (!this.#validate(candidate, [newViewId])) {
      return this.#createView(doc.id, null, { temporary: true, sourceViewId: preferredTab });
    }

    // Install the new view before publishing the config so Horizon always
    // sees a complete view map, then forget the replaced tab.
    this.tabViews[newViewId] = { id: newViewId, docId: doc.id, temporary: true };
    this.#installView(newViewId, doc);
    this.config = candidate;
    this.focusedViewId = newViewId;

    delete this.tabViews[oldViewId];
    this.views.delete(oldViewId);
    this.#contentSnippets.delete(oldViewId);
    this.#closeSnippets.delete(oldViewId);
    clearEditorViewState(oldViewId);
    if (this.reveals[oldViewId]) {
      const next = { ...this.reveals };
      delete next[oldViewId];
      this.reveals = next;
    }
    if (this.pendingClose?.viewId === oldViewId) this.pendingClose = null;
    if (this.viewsForDoc(oldView.docId).length === 0) this.#disposeDoc(oldView.docId);
    return newViewId;
  }

  /** Split the group showing `viewId`, duplicating that view in a new pane. */
  splitActiveView(viewId: string, side: SplitSide) {
    const view = this.tabViews[viewId];
    if (!view) return;
    if (view.temporary) this.pinView(viewId);
    const newViewId = this.#createView(view.docId, side, {
      preview: view.preview,
      sourceViewId: viewId,
    });
    if (newViewId) this.focusedViewId = newViewId;
  }

  /**
   * Show a rendered Markdown preview for the document behind `sourceViewId`.
   * A document has at most one preview view: a second request activates it.
   * The first preview opens in a split to the right of the source group.
   */
  openMarkdownPreview(sourceViewId: string): string | null {
    const view = this.tabViews[sourceViewId];
    if (!view) return null;
    const doc = this.docs[view.docId];
    if (!doc || doc.kind !== 'edit' || !isMarkdownPath(doc.path)) return null;
    // Opening a split preview is an explicit action: keep the source tab.
    if (view.temporary) this.pinView(sourceViewId);
    const existing = Object.values(this.tabViews).find((v) => v.docId === doc.id && v.preview);
    if (existing) {
      this.#activateView(existing.id);
      return existing.id;
    }
    return this.#createView(doc.id, 'right', { preview: true, sourceViewId });
  }

  /** From a Markdown preview tab, switch to (or reopen) its editor view. */
  openEditorView(sourcePreviewViewId: string): string | null {
    const source = this.tabViews[sourcePreviewViewId];
    if (!source) return null;
    const existing = Object.values(this.tabViews).find((v) => v.docId === source.docId && !v.preview);
    if (existing) {
      this.#activateView(existing.id);
      return existing.id;
    }
    return this.#createView(source.docId, null, { sourceViewId: sourcePreviewViewId });
  }

  /** Focus bookkeeping from EditorArea pointer/focus events. */
  noteFocusedView(viewId: string, fromTabBar = false) {
    if (!this.tabViews[viewId]) return;
    if (!fromTabBar) {
      this.focusedViewId = viewId;
      return;
    }
    // A tab-bar click keeps the same group; only adopt the group's active view.
    const group = findTabGroup(this.config, viewId);
    const active = group?.tabs[group.activeTabIndex];
    if (active && this.tabViews[active]) this.focusedViewId = active;
  }

  /** Called from EditorArea after Horizon changed the active tab itself. */
  noteGroupActiveView(viewId: string) {
    if (this.tabViews[viewId]) this.focusedViewId = viewId;
  }

  // --- Closing --------------------------------------------------------------

  hasDirtyDocs(): boolean {
    return Object.values(this.docs).some((d) => d.kind === 'edit' && d.dirty);
  }

  dirtyDocsUnder(path: string, isDir: boolean): number {
    return Object.values(this.docs).filter(
      (d) =>
        d.kind === 'edit' &&
        d.dirty &&
        (d.path === path || (isDir && isPathUnderDir(d.path, path))),
    ).length;
  }

  tryCloseView(viewId: string) {
    this.tryCloseViews([viewId]);
  }

  tryCloseViews(viewIds: readonly string[]) {
    for (let index = 0; index < viewIds.length; index++) {
      const viewId = viewIds[index];
      const view = this.tabViews[viewId];
      if (!view) continue;
      const doc = this.docs[view.docId];
      const lastView = this.viewsForDoc(view.docId).length <= 1;
      if (lastView && doc?.kind === 'edit' && doc.dirty) {
        this.pendingClose = { viewId, docId: view.docId };
        this.#pendingCloseRest = viewIds.slice(index + 1);
        return;
      }
      this.forceCloseView(viewId);
    }
  }

  closeTabs(viewId: string, scope: TabCloseScope) {
    const group = findTabGroup(this.config, viewId);
    if (!group) return;
    const targets = closeTargets(
      group.tabs,
      viewId,
      scope,
      (id) => !!this.tabViews[id]?.pinned,
    );
    this.tryCloseViews(targets);
  }

  cancelPendingClose() {
    this.pendingClose = null;
    this.#pendingCloseRest = [];
  }

  #resumePendingClose() {
    const rest = this.#pendingCloseRest;
    this.#pendingCloseRest = [];
    if (rest.length > 0) this.tryCloseViews(rest);
  }

  discardPendingClose() {
    const pending = this.pendingClose;
    if (!pending) return;
    this.pendingClose = null;
    this.forceCloseView(pending.viewId);
    this.#resumePendingClose();
  }

  async savePendingClose(): Promise<boolean> {
    const pending = this.pendingClose;
    if (!pending) return true;
    const ok = await this.saveDocument(pending.docId);
    if (!ok) return false;
    // The dialog may have been cancelled while the save was in flight.
    if (this.pendingClose?.viewId !== pending.viewId) return true;
    this.pendingClose = null;
    this.forceCloseView(pending.viewId);
    this.#resumePendingClose();
    return true;
  }

  forceCloseView(viewId: string) {
    const view = this.tabViews[viewId];
    if (!view) return;
    const group = findTabGroup(this.config, viewId);
    const wasFocused = this.focusedViewId === viewId;
    let neighbor: string | null = null;
    if (group) {
      const index = group.tabs.indexOf(viewId);
      neighbor = group.tabs[index + 1] ?? group.tabs[index - 1] ?? null;
    }

    const candidate = this.#cloneConfig();
    removeView(candidate, viewId);
    if (!this.#validate(candidate)) return;

    this.config = candidate;
    delete this.tabViews[viewId];
    this.views.delete(viewId);
    this.#contentSnippets.delete(viewId);
    this.#closeSnippets.delete(viewId);
    clearEditorViewState(viewId);
    if (this.reveals[viewId]) {
      const next = { ...this.reveals };
      delete next[viewId];
      this.reveals = next;
    }

    if (this.viewsForDoc(view.docId).length === 0) {
      this.#disposeDoc(view.docId);
    }
    if (wasFocused) {
      this.focusedViewId =
        neighbor && this.tabViews[neighbor] ? neighbor : firstActiveViewId(this.config);
    }
    if (this.pendingClose?.viewId === viewId) {
      this.pendingClose = null;
      this.#pendingCloseRest = [];
    }
  }

  closeDocsUnder(path: string, isDir: boolean) {
    const matching = Object.values(this.docs).filter(
      (d) => d.path === path || (isDir && isPathUnderDir(d.path, path)),
    );
    for (const doc of matching) this.forceCloseDoc(doc.id);
  }

  closeDocsAtPath(path: string) {
    const matching = Object.values(this.docs).filter((d) => d.path === path);
    for (const doc of matching) this.forceCloseDoc(doc.id);
  }

  forceCloseDoc(docId: string) {
    for (const viewId of this.viewsForDoc(docId)) {
      this.forceCloseView(viewId);
    }
    if (this.docs[docId] && this.viewsForDoc(docId).length === 0) {
      this.#disposeDoc(docId);
    }
  }

  #disposeDoc(docId: string) {
    const doc = this.docs[docId];
    const model = this.#models.get(docId);
    if (model) {
      model.dispose();
      this.#models.delete(docId);
    }
    if (doc?.previewUrl) URL.revokeObjectURL(doc.previewUrl);
    delete this.docs[docId];
  }

  // --- File-manager sync ----------------------------------------------------

  retargetPath(from: string, to: string): boolean {
    let changed = false;
    const docs = Object.values(this.docs);
    for (const doc of docs) {
      const next = retargetPathOnRename(doc.path, from, to);
      if (!next) continue;
      doc.path = next;
      doc.name = baseName(next);
      changed = true;
      const model = this.#models.get(doc.id);
      if (doc.kind === 'edit' && model) {
        monaco.editor.setModelLanguage(model, languageForPath(next));
        this.refreshViews(doc.id);
      } else {
        // Previews/info derive their content kind from the path; reload
        // with the new extension. Keep finished edit models untouched.
        doc.kind = classifyFile(next, false);
        if (doc.previewUrl) {
          URL.revokeObjectURL(doc.previewUrl);
          doc.previewUrl = null;
        }
        void this.loadDocument(doc.id);
        this.refreshViews(doc.id);
      }
    }
    return changed;
  }

  // --- Restore / persist / reset -------------------------------------------

  restore(saved: PersistedWorkspace | null) {
    if (this.restored) return;
    this.restored = true;
    if (!saved) return;

    // Documents, deduplicated by path and id.
    const docIdMap = new Map<string, string>();
    const seenPaths = new Set<string>();
    for (const d of saved.docs) {
      if (!d || typeof d.id !== 'string' || typeof d.path !== 'string') continue;
      if (!d.id || !d.path || seenPaths.has(d.path) || docIdMap.has(d.id)) continue;
      seenPaths.add(d.path);
      const doc = this.#createDocRecord(d.path);
      if (doc.id !== d.id) {
        // Preserve the saved id so config/views referencing it stay valid.
        delete this.docs[doc.id];
        doc.id = d.id;
        this.docs[d.id] = doc;
      }
      docIdMap.set(d.id, d.id);
    }

    for (const v of saved.views) {
      if (!v || typeof v.id !== 'string' || typeof v.docId !== 'string') continue;
      const doc = this.docs[docIdMap.get(v.docId) ?? ''];
      if (!doc || !v.id || this.tabViews[v.id]) continue;
      const pinned = v.pinned === true;
      this.tabViews[v.id] = {
        id: v.id,
        docId: doc.id,
        ...(v.preview ? { preview: true } : {}),
        ...(v.temporary && !v.preview && !pinned ? { temporary: true } : {}),
        ...(pinned ? { pinned: true } : {}),
      };
      this.#installView(v.id, doc);
    }

    const viewIds = Object.keys(this.tabViews);
    let candidate = sanitizeLayout(cloneConfig(saved.layout ?? {}));
    // Any tab missing from the saved tree gets appended so no restored
    // document silently disappears.
    const used = new Set(flattenViewIds(candidate));
    const missing = viewIds.filter((id) => !used.has(id));
    const first = candidate.root ? flattenViewIds({ root: candidate.root })[0] : undefined;
    if (missing.length > 0) {
      if (candidate.root && first) {
        const group = findTabGroup(candidate, first);
        if (group) {
          group.tabs.push(...missing);
        }
      } else {
        candidate.root = { tabs: missing as [Id, ...Id[]], activeTabIndex: missing.length - 1 };
      }
    }
    orderPinnedTabs(candidate, (id) => !!this.tabViews[id]?.pinned);
    if (!this.#validate(candidate)) {
      candidate = viewIds.length
        ? { root: { tabs: [...viewIds] as [Id, ...Id[]], activeTabIndex: 0 } }
        : {};
      if (!this.#validate(candidate)) candidate = {};
    }

    this.config = candidate;
    const savedActive = saved.activeViewId && this.tabViews[saved.activeViewId]
      ? saved.activeViewId
      : null;
    this.focusedViewId = savedActive && findTabGroup(candidate, savedActive)
      ? savedActive
      : firstActiveViewId(candidate);

    for (const doc of Object.values(this.docs)) {
      void this.loadDocument(doc.id);
    }
  }

  snapshotForSave() {
    // Git diff tabs are ephemeral and must not be restored as file paths.
    const gitDiffViews = new Set(
      Object.values(this.tabViews)
        .filter((v) => this.docs[v.docId]?.kind === 'git-diff')
        .map((v) => v.id),
    );
    const layout = cloneConfig($state.snapshot(this.config) as LayoutConfig);
    for (const viewId of gitDiffViews) removeView(layout, viewId);
    return {
      layout,
      docs: Object.values(this.docs)
        .filter((d) => d.kind !== 'git-diff')
        .map((d) => ({ id: d.id, path: d.path })),
      views: Object.values(this.tabViews)
        .filter((v) => !gitDiffViews.has(v.id))
        .map((v) => ({
          id: v.id,
          docId: v.docId,
          ...(v.preview ? { preview: true } : {}),
          ...(v.temporary && !v.preview ? { temporary: true } : {}),
          ...(v.pinned ? { pinned: true } : {}),
        })),
      activeViewId:
        this.focusedViewId && !gitDiffViews.has(this.focusedViewId) ? this.focusedViewId : null,
    };
  }

  reset() {
    for (const viewId of Object.keys(this.tabViews)) {
      this.views.delete(viewId);
    }
    for (const doc of Object.values(this.docs)) {
      const model = this.#models.get(doc.id);
      if (model) model.dispose();
      if (doc.previewUrl) URL.revokeObjectURL(doc.previewUrl);
    }
    this.#models.clear();
    this.#contentSnippets.clear();
    this.#closeSnippets.clear();
    this.#closeButtons.clear();
    this.#saving.clear();
    clearAllEditorViewStates();
    this.docs = {};
    this.tabViews = {};
    this.config = {};
    this.focusedViewId = null;
    this.reveals = {};
    this.pendingClose = null;
    this.#pendingCloseRest = [];
    this.restored = false;
  }
}

export const workbench = new WorkbenchState();
