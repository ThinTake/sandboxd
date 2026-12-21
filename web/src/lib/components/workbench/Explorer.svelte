<script lang="ts">
  import { onDestroy, onMount, untrack } from 'svelte';
  import { SvelteSet } from 'svelte/reactivity';
  import { toast } from 'svelte-sonner';
  import * as AlertDialog from '#lib/components/ui/alert-dialog/index.js';
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Badge } from '#lib/components/ui/badge/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as ContextMenu from '#lib/components/ui/context-menu/index.js';
  import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.js';
  import * as Empty from '#lib/components/ui/empty/index.js';
  import { Input } from '#lib/components/ui/input/index.js';
  import { Progress } from '#lib/components/ui/progress/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
  import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
  import ChevronsDownUpIcon from '@lucide/svelte/icons/chevrons-down-up';
  import CopyIcon from '@lucide/svelte/icons/copy';
  import DownloadIcon from '@lucide/svelte/icons/download';
  import EllipsisIcon from '@lucide/svelte/icons/ellipsis';
  import FileArchiveIcon from '@lucide/svelte/icons/file-archive';
  import FileIcon from '@lucide/svelte/icons/file';
  import FilePlusIcon from '@lucide/svelte/icons/file-plus';
  import FolderGit2Icon from '@lucide/svelte/icons/folder-git-2';
  import FolderIcon from '@lucide/svelte/icons/folder';
  import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
  import FolderPlusIcon from '@lucide/svelte/icons/folder-plus';
  import PackageOpenIcon from '@lucide/svelte/icons/package-open';
  import PencilIcon from '@lucide/svelte/icons/pencil';
  import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
  import ScissorsIcon from '@lucide/svelte/icons/scissors';
  import SquareTerminalIcon from '@lucide/svelte/icons/square-terminal';
  import Trash2Icon from '@lucide/svelte/icons/trash-2';
  import UploadIcon from '@lucide/svelte/icons/upload';
  import XIcon from '@lucide/svelte/icons/x';
  import {
    compressPath,
    copyFile,
    deleteFile,
    downloadFile,
    extractArchive,
    getGitStatus,
    joinPath,
    listFiles,
    mkdir,
    parentPath,
    renameFile,
    uploadFileWithProgress,
    writeFile,
    type FileEntry,
    type GitStatus,
  } from '#lib/api.js';
  import {
    archiveKind,
    baseName,
    collectExpandedPaths,
    formatSize,
    isPathUnderDir,
    relativePath,
    retargetPathOnRename,
  } from '#lib/fileKind.js';
  import {
    buildGitTreeState,
    gitDecorationFor,
    type GitDecoration,
  } from '#lib/gitFileState.js';
  import {
    baseNamePath,
    isSameOrDescendantPath,
    nextSelection,
  } from '#lib/selection.js';
  import { joinDropPath, resolveDropDir, uploadPercent } from '#lib/upload.js';
  import { terminals } from '#lib/state/terminals.svelte.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { isMobile } from '#lib/state/viewport.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';

  type Row =
    | { kind: 'entry'; entry: FileEntry; depth: number; parentDir: string }
    | { kind: 'create'; depth: number; dir: string };

  type CreateKind = 'file' | 'folder';
  type UploadStatus = 'queued' | 'uploading' | 'done' | 'error' | 'cancelled';
  interface UploadItem {
    id: number;
    file: File;
    dir: string;
    status: UploadStatus;
    loaded: number;
    total: number;
    error: string;
  }
  interface DeleteItem {
    path: string;
    isDir: boolean;
    name: string;
  }
  interface PastePlan {
    targetDir: string;
    items: string[];
    collisions: string[];
    mode: 'copy' | 'cut';
  }

  let rootDir = $state('.');
  let rootDisplay = $state('');
  let entriesByDir = $state<Record<string, FileEntry[]>>({});
  let expanded = $state<Record<string, boolean>>({});
  let loadingDirs = $state<Record<string, boolean>>({});
  let treeError = $state('');
  let loadingRoot = $state(true);
  let busy = $state(false);
  let treeEl: HTMLDivElement;
  let fileInput: HTMLInputElement;

  const selected = new SvelteSet<string>();
  let anchor = $state<string | null>(null);
  let activePath = $state<string | null>(null);

  let creating = $state<{ dir: string; kind: CreateKind; value: string } | null>(null);
  let renaming = $state<{ path: string; value: string } | null>(null);
  let pendingDelete = $state<DeleteItem[] | null>(null);
  let pendingPaste = $state<PastePlan | null>(null);
  let clipboard = $state<{ mode: 'copy' | 'cut'; paths: string[] } | null>(null);
  let dragActive = $state(false);
  let dropRow = $state<string | null>(null);
  // Row targeted by the most recent right-click; null means the blank area.
  let contextEntryPath = $state<string | null>(null);
  let uploads = $state<UploadItem[]>([]);
  let uploadRunning = false;
  let nextUploadId = 1;
  const uploadControllers = new Map<number, AbortController>();

  let gitStatus = $state<GitStatus | null>(null);
  let gitRequestSeq = 0;
  const gitState = $derived(buildGitTreeState(gitStatus));

  const activeDocPath = $derived(workbench.activeDocPath);

  function sortEntries(entries: FileEntry[]): FileEntry[] {
    return [...entries].sort((a, b) => {
      if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1;
      return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' });
    });
  }

  const rows = $derived.by<Row[]>(() => {
    const out: Row[] = [];
    const walk = (dir: string, depth: number) => {
      const list = entriesByDir[dir];
      if (list) {
        for (const entry of list) {
          out.push({ kind: 'entry', entry, depth, parentDir: dir });
          if (entry.is_dir && expanded[entry.path]) walk(entry.path, depth + 1);
        }
      }
      if (creating && creating.dir === dir) {
        out.push({ kind: 'create', depth, dir });
      }
    };
    if (rootDir && entriesByDir[rootDir]) walk(rootDir, 0);
    return out;
  });

  const visiblePaths = $derived(
    rows.filter((r): r is Extract<Row, { kind: 'entry' }> => r.kind === 'entry').map((r) => r.entry.path),
  );
  const entryIndex = $derived.by(() => {
    const map = new Map<string, FileEntry>();
    for (const row of rows) if (row.kind === 'entry') map.set(row.entry.path, row.entry);
    return map;
  });
  const selectedCount = $derived(selected.size);
  const contextEntry = $derived(
    contextEntryPath ? (entryIndex.get(contextEntryPath) ?? null) : null,
  );
  const expandedCount = $derived(Object.values(expanded).filter(Boolean).length);
  const dirtyDeleteCount = $derived(
    pendingDelete
      ? pendingDelete.reduce((sum, item) => sum + workbench.dirtyDocsUnder(item.path, item.isDir), 0)
      : 0,
  );

  // Capture phase runs before the Bits UI context-menu trigger's bubble
  // handler, so the menu knows whether the click landed on a row or blank
  // space by the time Content renders.
  function onTreeContextMenuCapture(event: MouseEvent) {
    const target = event.target as Element | null;
    const row = target?.closest('[data-path]') ?? null;
    if (row && treeEl?.contains(row)) {
      const path = row.getAttribute('data-path');
      if (!path) return;
      contextEntryPath = path;
      activePath = path;
      // Right-clicking an unselected row selects it; right-clicking inside a
      // multi-selection keeps the selection so bulk actions apply to all.
      if (!selected.has(path)) {
        selected.clear();
        selected.add(path);
        anchor = path;
      }
      return;
    }
    contextEntryPath = null;
    // Right-clicking blank space targets the workspace root, not the last
    // selected directory (blank-area New File/Folder/Paste go to the root).
    if (!renaming && !creating) clearSelection();
  }

  // Single-click on blank tree space resets selection/active back to the
  // workspace root (targetDir() then resolves to rootDir).
  function onTreeClick(event: MouseEvent) {
    const target = event.target as Element | null;
    if (!target || target.closest('[data-path]')) return;
    if (target.closest('button, input, textarea, a')) return;
    if (renaming || creating) return;
    clearSelection();
  }

  function targetDir(): string {
    if (selected.size === 1) {
      const [only] = [...selected];
      const entry = entryIndex.get(only);
      if (entry?.is_dir) return entry.path;
    }
    return rootDir;
  }

  // --- Loading ---------------------------------------------------------------

  async function refreshGit() {
    const seq = ++gitRequestSeq;
    try {
      const next = await getGitStatus();
      if (seq !== gitRequestSeq) return;
      gitStatus = next;
    } catch {
      if (seq !== gitRequestSeq) return;
      gitStatus = null;
    }
  }

  function gitForPath(path: string): GitDecoration {
    return gitDecorationFor(gitState, relativePath(path, rootDir));
  }

  function gitNameClass(git: GitDecoration): string {
    if (git.ignored) return 'opacity-50';
    if (git.change === 'unstaged') return 'text-amber-500';
    if (git.change === 'staged') return 'text-emerald-500';
    return '';
  }

  async function loadRoot() {
    loadingRoot = true;
    treeError = '';
    gitStatus = null;
    void refreshGit();
    try {
      const listing = await listFiles('.');
      rootDir = listing.path;
      rootDisplay = listing.path;
      entriesByDir = { [rootDir]: sortEntries(listing.entries) };
      expanded = {};
      selected.clear();
      anchor = null;
      activePath = null;
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    } finally {
      loadingRoot = false;
    }
  }

  // Reload the tree when the active workspace directory is switched.
  $effect(() => {
    const dir = workspaceStore.dir;
    if (!dir) return;
    const current = (rootDisplay || rootDir).replace(/[\\/]+$/, '');
    const next = dir.replace(/[\\/]+$/, '');
    if (current === next) return;
    untrack(() => void loadRoot());
  });

  async function loadDir(dir: string) {
    if (loadingDirs[dir]) return;
    loadingDirs = { ...loadingDirs, [dir]: true };
    try {
      const listing = await listFiles(dir);
      entriesByDir = { ...entriesByDir, [dir]: sortEntries(listing.entries) };
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    } finally {
      loadingDirs = { ...loadingDirs, [dir]: false };
    }
  }

  async function refreshAll() {
    busy = true;
    treeError = '';
    void refreshGit();
    try {
      const expandedBefore = Object.keys(expanded).filter((p) => expanded[p]);
      const listing = await listFiles('.');
      const nextRoot = listing.path;
      const nextEntries: Record<string, FileEntry[]> = {
        [nextRoot]: sortEntries(listing.entries),
      };
      const nextExpanded: Record<string, boolean> = {};
      for (const oldPath of expandedBefore) {
        const mapped = oldPath === rootDir ? nextRoot : oldPath;
        if (mapped === nextRoot) continue;
        try {
          const sub = await listFiles(mapped);
          nextEntries[mapped] = sortEntries(sub.entries);
          nextExpanded[mapped] = true;
        } catch {
          // Directory vanished; drop its expansion.
        }
      }
      rootDir = nextRoot;
      rootDisplay = nextRoot;
      entriesByDir = nextEntries;
      expanded = nextExpanded;
      // Prune selection entries that no longer exist.
      for (const path of [...selected]) {
        const parent = parentPath(path);
        const stillThere = (nextEntries[parent] ?? []).some((e) => e.path === path);
        if (!stillThere) selected.delete(path);
      }
      if (activePath && !visiblePaths.includes(activePath)) activePath = null;
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    } finally {
      busy = false;
    }
  }

  async function refreshDir(dir: string) {
    try {
      const listing = await listFiles(dir);
      entriesByDir = { ...entriesByDir, [dir]: sortEntries(listing.entries) };
    } catch {
      // keep stale listing; refreshAll surfaces errors
    }
    void refreshGit();
  }

  async function toggleDir(entry: FileEntry) {
    if (expanded[entry.path]) {
      expanded = { ...expanded, [entry.path]: false };
      return;
    }
    expanded = { ...expanded, [entry.path]: true };
    if (!entriesByDir[entry.path]) await loadDir(entry.path);
  }

  function collapseAll() {
    expanded = {};
  }

  // --- Selection / focus -----------------------------------------------------

  function moveFocus(delta: number) {
    const paths = visiblePaths;
    if (paths.length === 0) return;
    const idx = activePath ? paths.indexOf(activePath) : -1;
    const next = idx < 0 ? 0 : Math.max(0, Math.min(paths.length - 1, idx + delta));
    const path = paths[next];
    if (!path) return;
    activePath = path;
    selected.clear();
    selected.add(path);
    anchor = path;
    focusRow(path);
  }

  function focusRow(path: string) {
    requestAnimationFrame(() => {
      const el = treeEl?.querySelector<HTMLElement>(`[data-path="${CSS.escape(path)}"]`);
      el?.focus();
    });
  }

  async function activateEntry(
    entry: FileEntry,
    opts: { focusEditor?: boolean; pin?: boolean } = {},
  ) {
    if (entry.is_dir) {
      await toggleDir(entry);
      activePath = entry.path;
    } else {
      activePath = entry.path;
      if (opts.pin) {
        workbench.openFile(entry.path, { focus: opts.focusEditor ?? false, pin: true });
      } else {
        // Single click opens a replaceable preview tab until pinned or edited.
        workbench.openFile(entry.path, { focus: opts.focusEditor ?? false, temporary: true });
      }
      if (isMobile.current) ui.setSidebarCollapsed(true);
    }
  }

  async function handleRowClick(
    entry: FileEntry,
    mods: { ctrlOrMeta?: boolean; shiftKey?: boolean } = {},
  ) {
    if (renaming) return;
    const result = nextSelection({
      visiblePaths,
      selected,
      anchor,
      clicked: entry.path,
      ...mods,
    });
    selected.clear();
    for (const path of result.selected) selected.add(path);
    anchor = result.anchor;
    if (result.activate) {
      activePath = entry.path;
      await activateEntry(entry);
    } else {
      activePath = entry.path;
    }
  }

  function selectAllVisible() {
    selected.clear();
    for (const path of visiblePaths) selected.add(path);
    anchor = visiblePaths[0] ?? null;
  }

  function clearSelection() {
    selected.clear();
    anchor = null;
    activePath = null;
  }

  // --- Inline create / rename ------------------------------------------------

  function beginCreate(kind: CreateKind, dir?: string) {
    const base = dir ?? targetDir();
    creating = { dir: base, kind, value: '' };
    renaming = null;
    activePath = null;
    if (base !== rootDir) {
      expanded = { ...expanded, [base]: true };
      if (!entriesByDir[base]) void loadDir(base);
    }
  }

  async function openTerminalAt(entry: FileEntry) {
    if (!entry.is_dir) return;
    activePath = entry.path;
    ui.setTerminalPanelOpen(true);
    if (isMobile.current) ui.setSidebarCollapsed(true);
    // Pass the folder as the cwd and use its name as the tab title.
    await terminals.create(entry.path, entry.name);
  }

  async function openTerminalAtRoot() {
    const title = rootDisplay && rootDisplay !== '.' ? baseName(rootDisplay) : 'workspace';
    ui.setTerminalPanelOpen(true);
    if (isMobile.current) ui.setSidebarCollapsed(true);
    await terminals.create(rootDir, title);
  }

  /** Match nested separators in a typed name to the parent directory style. */
  function withDirSeparators(dir: string, name: string): string {
    const sep = dir.includes('\\') && !dir.includes('/') ? '\\' : '/';
    return name.replace(/[\\/]+/g, sep);
  }

  async function commitCreate() {
    const plan = creating;
    if (!plan) return;
    creating = null;
    const name = plan.value.trim();
    if (!name) return;
    const dest = joinPath(plan.dir, withDirSeparators(plan.dir, name));
    treeError = '';
    try {
      if (plan.kind === 'folder') {
        await mkdir(dest);
        expanded = { ...expanded, [dest]: true };
      } else {
        await writeFile(dest, '');
      }
      await refreshAll();
      if (plan.kind === 'file') workbench.openFile(dest);
      activePath = dest;
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    }
  }

  function beginRename(entry: FileEntry) {
    renaming = { path: entry.path, value: entry.name };
    creating = null;
  }

  async function commitRename(entry: FileEntry) {
    const current = renaming;
    if (!current || current.path !== entry.path) return;
    renaming = null;
    const name = current.value.trim();
    if (!name || name === entry.name) return;
    const dir = parentPath(entry.path);
    const to =
      name.includes('/') || name.includes('\\')
        ? withDirSeparators(dir, name.trim())
        : joinPath(dir, name);
    treeError = '';
    try {
      await renameFile(entry.path, to);
      remapTreeAfterRename(entry.path, to);
      workbench.retargetPath(entry.path, to);
      remapAfterRename(entry.path, to);
      await refreshAll();
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    }
  }

  function remapTreeAfterRename(from: string, to: string) {
    const nextEntries: Record<string, FileEntry[]> = {};
    for (const [dir, list] of Object.entries(entriesByDir)) {
      const nextDir = dir === from || isPathUnderDir(dir, from)
        ? (to + dir.slice(from.length))
        : dir;
      nextEntries[nextDir] = list.map((e) => {
        const mapped = retargetPathOnRename(e.path, from, to);
        return mapped ? { ...e, path: mapped, name: baseName(mapped) } : e;
      });
    }
    entriesByDir = nextEntries;
    const nextExpanded: Record<string, boolean> = {};
    for (const [dir, on] of Object.entries(expanded)) {
      if (!on) continue;
      const mapped = retargetPathOnRename(dir, from, to) ?? dir;
      nextExpanded[mapped] = true;
    }
    expanded = nextExpanded;
  }

  function remapAfterRename(from: string, to: string) {
    const nextSelected = new Set<string>();
    for (const path of selected) nextSelected.add(retargetPathOnRename(path, from, to) ?? path);
    selected.clear();
    for (const path of nextSelected) selected.add(path);
    if (anchor) anchor = retargetPathOnRename(anchor, from, to) ?? anchor;
    if (activePath) activePath = retargetPathOnRename(activePath, from, to) ?? activePath;
  }

  // --- Delete / download / paths --------------------------------------------

  function requestDelete(paths: string[]) {
    const items = paths
      .map((path) => entryIndex.get(path))
      .filter((e): e is FileEntry => !!e)
      .map((e) => ({ path: e.path, isDir: e.is_dir, name: e.name }));
    if (items.length > 0) pendingDelete = items;
  }

  function requestDeleteSelection() {
    requestDelete([...selected]);
  }

  async function confirmDelete() {
    const items = pendingDelete;
    pendingDelete = null;
    if (!items || items.length === 0) return;
    busy = true;
    treeError = '';
    const errors: string[] = [];
    for (const item of items) {
      try {
        await deleteFile(item.path, item.isDir);
        workbench.closeDocsUnder(item.path, item.isDir);
        selected.delete(item.path);
        if (anchor === item.path) anchor = null;
        if (activePath && (activePath === item.path || (item.isDir && isPathUnderDir(activePath, item.path)))) {
          activePath = null;
        }
      } catch (err) {
        errors.push(`${item.name}: ${err instanceof Error ? err.message : String(err)}`);
      }
    }
    await refreshAll();
    busy = false;
    if (errors.length > 0) treeError = `Delete failed — ${errors.join('; ')}`;
  }

  async function downloadEntry(entry: FileEntry) {
    treeError = '';
    try {
      const blob = await downloadFile(entry.path);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = entry.name;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    }
  }

  async function compressEntry(entry: FileEntry) {
    if (busy) return;
    busy = true;
    treeError = '';
    try {
      const result = await compressPath(entry.path);
      await refreshAll();
      activePath = result.path;
      selected.clear();
      selected.add(result.path);
      anchor = result.path;
      toast.success(`Created ${baseName(result.path)}`);
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    } finally {
      busy = false;
    }
  }

  async function extractEntry(entry: FileEntry) {
    if (busy) return;
    busy = true;
    treeError = '';
    try {
      const result = await extractArchive(entry.path);
      await refreshAll();
      expanded = { ...expanded, [result.path]: true };
      await loadDir(result.path);
      activePath = result.path;
      selected.clear();
      selected.add(result.path);
      anchor = result.path;
      toast.success(`Extracted to ${baseName(result.path)}`);
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    } finally {
      busy = false;
    }
  }

  async function copyPath(path: string) {
    try {
      await navigator.clipboard.writeText(path);
    } catch {
      toast.error('Could not copy path to the clipboard');
    }
  }

  // --- Internal clipboard copy/cut/paste ------------------------------------

  function setClipboard(mode: 'copy' | 'cut', paths?: string[]) {
    const list = (paths && paths.length > 0 ? paths : [...selected]).filter((p) => entryIndex.has(p));
    if (list.length === 0) return;
    clipboard = { mode, paths: list };
  }

  async function dirEntries(dir: string): Promise<FileEntry[]> {
    if (entriesByDir[dir]) return entriesByDir[dir];
    const listing = await listFiles(dir);
    const sorted = sortEntries(listing.entries);
    entriesByDir = { ...entriesByDir, [dir]: sorted };
    return sorted;
  }

  async function pasteInto(target: string) {
    const clip = clipboard;
    if (!clip || clip.paths.length === 0) return;
    try {
      const existing = await dirEntries(target);
      const existingNames = new Set(existing.map((e) => e.name));
      const items = clip.paths.filter((src) => {
        const entry = entryIndex.get(src);
        if (!entry) return false;
        if (entry.is_dir && isSameOrDescendantPath(src, target)) return false;
        const dest = joinPath(target, baseName(src));
        if (dest === src) return false;
        return true;
      });
      if (items.length === 0) return;
      const collisions = items.filter((src) => existingNames.has(baseName(src)));
      if (collisions.length > 0) {
        pendingPaste = { targetDir: target, items, collisions, mode: clip.mode };
        return;
      }
      await executePaste(target, items, new Set(), clip.mode);
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    }
  }

  async function executePaste(
    target: string,
    items: string[],
    overwrite: Set<string>,
    mode: 'copy' | 'cut',
  ) {
    const errors: string[] = [];
    let changed = false;
    for (const src of items) {
      const entry = entryIndex.get(src);
      const isDir = entry?.is_dir ?? false;
      const dest = joinPath(target, baseName(src));
      const canOverwrite = overwrite.has(src);
      if (!canOverwrite) {
        const existing = entriesByDir[target] ?? [];
        if (existing.some((e) => e.name === baseName(src))) continue;
      }
      try {
        if (mode === 'cut' && canOverwrite) workbench.closeDocsAtPath(dest);
        await copyFile(src, dest, canOverwrite);
        if (mode === 'cut') {
          await deleteFile(src, isDir);
          workbench.retargetPath(src, dest);
          selected.delete(src);
        }
        changed = true;
      } catch (err) {
        errors.push(`${baseName(src)}: ${err instanceof Error ? err.message : String(err)}`);
      }
    }
    if (mode === 'cut' && changed) clipboard = null;
    if (changed) await refreshAll();
    if (errors.length > 0) treeError = `Paste failed — ${errors.join('; ')}`;
  }

  async function confirmPaste(overwriteAll: boolean) {
    const plan = pendingPaste;
    pendingPaste = null;
    if (!plan) return;
    await executePaste(
      plan.targetDir,
      plan.items,
      overwriteAll ? new Set(plan.collisions) : new Set(),
      plan.mode,
    );
  }

  // --- Uploads ---------------------------------------------------------------

  function hasFiles(event: DragEvent): boolean {
    return !!event.dataTransfer && Array.from(event.dataTransfer.types).includes('Files');
  }

  function enqueueUploads(entries: { file: File; dir: string }[]) {
    if (entries.length === 0) return;
    for (const entry of entries) {
      uploads.push({
        id: nextUploadId++,
        file: entry.file,
        dir: entry.dir,
        status: 'queued',
        loaded: 0,
        total: entry.file.size,
        error: '',
      });
    }
    void runUploads();
  }

  async function runUploads() {
    if (uploadRunning) return;
    uploadRunning = true;
    try {
      for (;;) {
        const item = uploads.find((u) => u.status === 'queued');
        if (!item) break;
        const controller = new AbortController();
        uploadControllers.set(item.id, controller);
        item.status = 'uploading';
        item.loaded = 0;
        item.error = '';
        try {
          await uploadFileWithProgress(item.dir, item.file, {
            signal: controller.signal,
            onProgress: (loaded, total) => {
              item.loaded = loaded;
              item.total = total;
            },
          });
          item.status = 'done';
          item.loaded = item.file.size;
          item.total = item.file.size;
        } catch (err) {
          if (err instanceof DOMException && err.name === 'AbortError') {
            item.status = 'cancelled';
          } else {
            item.status = 'error';
            item.error = err instanceof Error ? err.message : String(err);
          }
        } finally {
          uploadControllers.delete(item.id);
        }
        if (item.status === 'done') {
          try {
            await refreshDir(item.dir);
          } catch {
            // Upload succeeded; the next refresh picks it up.
          }
        }
      }
    } finally {
      uploadRunning = false;
    }
  }

  function cancelUpload(item: UploadItem) {
    if (item.status === 'queued') item.status = 'cancelled';
    else if (item.status === 'uploading') uploadControllers.get(item.id)?.abort();
  }

  function dismissUpload(item: UploadItem) {
    if (item.status === 'queued' || item.status === 'uploading') return;
    uploads = uploads.filter((u) => u.id !== item.id);
  }

  function onUploadInput(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const files = input.files ? Array.from(input.files) : [];
    input.value = '';
    enqueueUploads(files.map((file) => ({ file, dir: targetDir() })));
  }

  async function collectDroppedEntries(items: DataTransferItem[], dir: string) {
    const entries = items
      .filter((item) => item.kind === 'file')
      .map((item) =>
        typeof item.webkitGetAsEntry === 'function' ? item.webkitGetAsEntry() : null,
      )
      .filter((entry): entry is FileSystemEntry => entry !== null);
    const out: { file: File; dir: string }[] = [];
    const walk = async (entry: FileSystemEntry, target: string): Promise<void> => {
      if (entry.isFile) {
        const file = await new Promise<File>((resolve, reject) =>
          (entry as FileSystemFileEntry).file(resolve, reject),
        );
        out.push({ file, dir: target });
        return;
      }
      if (entry.isDirectory) {
        const reader = (entry as FileSystemDirectoryEntry).createReader();
        const subdir = joinDropPath(target, entry.name);
        for (;;) {
          const batch = await new Promise<FileSystemEntry[]>((resolve, reject) =>
            reader.readEntries(resolve, reject),
          );
          if (batch.length === 0) break;
          for (const child of batch) await walk(child, subdir);
        }
      }
    };
    for (const entry of entries) await walk(entry, dir);
    return out;
  }

  async function handleDrop(event: DragEvent) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    event.stopPropagation();
    const targetPath = dropRow ?? (rootDir || '.');
    const targetEntry = targetPath === rootDir ? null : entryIndex.get(targetPath);
    const dir = resolveDropDir(
      targetEntry ? { path: targetEntry.path, isDir: targetEntry.is_dir } : null,
      rootDir,
    );
    const items = event.dataTransfer?.items;
    dragActive = false;
    dropRow = null;
    if (!items || items.length === 0) return;
    try {
      const collected = await collectDroppedEntries(Array.from(items), dir);
      enqueueUploads(collected);
    } catch (err) {
      treeError = err instanceof Error ? err.message : String(err);
    }
  }

  function onRowDragOver(event: DragEvent, entry: FileEntry) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    event.stopPropagation();
    dropRow = entry.is_dir ? entry.path : parentPath(entry.path);
  }

  function onTreeDragEnter(event: DragEvent) {
    if (!hasFiles(event)) return;
    dragActive = true;
  }

  function onTreeDragLeave(event: DragEvent) {
    if (event.currentTarget === event.target) {
      dragActive = false;
      dropRow = null;
    }
  }

  function onWindowDragOver(event: DragEvent) {
    if (hasFiles(event)) event.preventDefault();
  }

  function onWindowDrop(event: DragEvent) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    dragActive = false;
    dropRow = null;
  }

  // --- Keyboard --------------------------------------------------------------

  function onTreeKeydown(event: KeyboardEvent) {
    const target = event.target as HTMLElement | null;
    if (target?.closest('input, textarea')) return;
    const mod = event.ctrlKey || event.metaKey;
    const key = event.key;

    if (mod && key.toLowerCase() === 'a') {
      event.preventDefault();
      selectAllVisible();
      return;
    }
    if (mod && key.toLowerCase() === 'c') {
      event.preventDefault();
      setClipboard('copy');
      return;
    }
    if (mod && key.toLowerCase() === 'x') {
      event.preventDefault();
      setClipboard('cut');
      return;
    }
    if (mod && key.toLowerCase() === 'v') {
      event.preventDefault();
      void pasteInto(targetDir());
      return;
    }
    if (key === 'ArrowDown') {
      event.preventDefault();
      moveFocus(1);
      return;
    }
    if (key === 'ArrowUp') {
      event.preventDefault();
      moveFocus(-1);
      return;
    }
    const current = activePath ? entryIndex.get(activePath) : null;
    if (key === 'ArrowRight') {
      event.preventDefault();
      if (current?.is_dir) {
        if (!expanded[current.path]) {
          void toggleDir(current);
        } else {
          const idx = visiblePaths.indexOf(current.path);
          const child = visiblePaths[idx + 1];
          if (child) {
            activePath = child;
            selected.clear();
            selected.add(child);
            anchor = child;
            focusRow(child);
          }
        }
      }
      return;
    }
    if (key === 'ArrowLeft') {
      event.preventDefault();
      if (current?.is_dir && expanded[current.path]) {
        void toggleDir(current);
      } else if (current) {
        const parent = parentPath(current.path);
        if (visiblePaths.includes(parent)) {
          activePath = parent;
          selected.clear();
          selected.add(parent);
          anchor = parent;
          focusRow(parent);
        }
      }
      return;
    }
    if (key === 'Enter' || key === ' ') {
      event.preventDefault();
      if (current) {
        // Enter opens and pins; Space previews without pinning.
        void activateEntry(
          current,
          key === 'Enter' ? { focusEditor: true, pin: true } : {},
        );
      }
      return;
    }
    if (key === 'F2') {
      event.preventDefault();
      if (current) beginRename(current);
      return;
    }
    if (key === 'Delete' || key === 'Backspace') {
      event.preventDefault();
      requestDeleteSelection();
      return;
    }
    if (key === 'Escape') {
      clearSelection();
      if (creating) creating = null;
      if (renaming) renaming = null;
    }
  }

  function onWindowKeydown(event: KeyboardEvent) {
    if (event.key === 'Escape') {
      if (creating) creating = null;
      if (renaming) renaming = null;
    }
  }

  // autofocus attribute alone loses to the context menu's focus-restore on
  // close; refocus after mount (rAF defers past the menu teardown).
  function focusTreeInput(selector: string) {
    const raf = requestAnimationFrame(() => {
      const el = treeEl?.querySelector<HTMLInputElement>(selector);
      if (!el) return;
      el.focus();
      el.select();
    });
    return () => cancelAnimationFrame(raf);
  }

  $effect(() => {
    if (creating) return focusTreeInput('input[data-create-name]');
  });

  $effect(() => {
    if (renaming) return focusTreeInput('input[data-rename-name]');
  });

  $effect(() => {
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') void refreshGit();
    }, 3000);
    return () => clearInterval(timer);
  });

  onMount(() => {
    window.addEventListener('dragover', onWindowDragOver);
    window.addEventListener('drop', onWindowDrop);
    window.addEventListener('keydown', onWindowKeydown);
    void loadRoot();
  });

  onDestroy(() => {
    gitRequestSeq += 1;
    window.removeEventListener('dragover', onWindowDragOver);
    window.removeEventListener('drop', onWindowDrop);
    window.removeEventListener('keydown', onWindowKeydown);
    for (const controller of uploadControllers.values()) controller.abort();
  });
</script>

{#snippet rowContent(row: Extract<Row, { kind: 'entry' }>)}
  {@const entry = row.entry}
  {@const git = gitForPath(entry.path)}
  {#if renaming?.path === entry.path}
    <span
      class="flex size-4 shrink-0 items-center justify-center {git.ignored ? 'opacity-50' : ''}"
    >
      {#if entry.is_dir}
        {#if git.submodule}
          <FolderGit2Icon class="size-4 text-muted-foreground" />
        {:else}
          <FolderIcon class="size-4 text-muted-foreground" />
        {/if}
      {:else}
        <FileIcon class="size-4 text-muted-foreground" />
      {/if}
    </span>
    <Input
      class="h-6 min-w-0 flex-1 rounded-sm px-1 py-0 text-xs"
      aria-label="Rename {entry.name}"
      data-rename-name=""
      bind:value={renaming.value}
      autofocus
      onfocus={(event) => event.currentTarget.select()}
      onkeydown={(event) => {
        if (event.key === 'Enter') {
          event.preventDefault();
          void commitRename(entry);
        } else if (event.key === 'Escape') {
          event.preventDefault();
          renaming = null;
        }
      }}
      onblur={() => void commitRename(entry)}
      onclick={(event) => event.stopPropagation()}
    />
  {:else}
    <span
      class="flex size-4 shrink-0 items-center justify-center text-muted-foreground {git.ignored
        ? 'opacity-50'
        : ''}"
    >
      {#if entry.is_dir}
        {#if git.submodule}
          <FolderGit2Icon class="size-4" />
        {:else if expanded[entry.path]}
          <FolderOpenIcon class="size-4" />
        {:else}
          <FolderIcon class="size-4" />
        {/if}
      {:else}
        <FileIcon class="size-4" />
      {/if}
    </span>
    <span class="truncate {gitNameClass(git)}">{entry.name}</span>
    {#if entry.is_dir}
      {#if loadingDirs[entry.path]}
        <Spinner class="ml-auto size-3 text-muted-foreground" />
      {/if}
    {:else}
      <span class="ml-auto shrink-0 text-[10px] tabular-nums text-muted-foreground opacity-100 md:opacity-0 md:group-hover/row:opacity-100">
        {formatSize(entry.size)}
      </span>
    {/if}
  {/if}
{/snippet}

<div class="flex h-full min-h-0 flex-col">
  <div class="flex shrink-0 items-center gap-0.5 border-b border-border/70 px-2 py-1.5">
    <div class="flex min-w-0 flex-1 items-center gap-1 text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
      <span class="truncate">Explorer</span>
    </div>
    <Button
      size="icon-xs"
      variant="ghost"
      class="size-7 md:size-6"
      aria-label="New file"
      title="New file"
      onclick={() => beginCreate('file')}
    >
      <FilePlusIcon />
    </Button>
    <Button
      size="icon-xs"
      variant="ghost"
      class="size-7 md:size-6"
      aria-label="New folder"
      title="New folder"
      onclick={() => beginCreate('folder')}
    >
      <FolderPlusIcon />
    </Button>
    <Button
      size="icon-xs"
      variant="ghost"
      class="size-7 md:size-6"
      aria-label="Upload files"
      title="Upload files to the selected folder"
      onclick={() => fileInput?.click()}
    >
      <UploadIcon />
    </Button>
    <input type="file" multiple hidden bind:this={fileInput} onchange={onUploadInput} />
    <Button
      size="icon-xs"
      variant="ghost"
      class="size-7 md:size-6"
      aria-label="Refresh explorer"
      title="Refresh"
      disabled={busy}
      onclick={() => void refreshAll()}
    >
      {#if busy}
        <Spinner />
      {:else}
        <RefreshCwIcon />
      {/if}
    </Button>
    <DropdownMenu.Root>
      <DropdownMenu.Trigger>
        {#snippet child({ props })}
          <Button {...props} size="icon-xs" variant="ghost" class="size-7 md:size-6" aria-label="More explorer actions" title="More actions">
            <EllipsisIcon />
          </Button>
        {/snippet}
      </DropdownMenu.Trigger>
      <DropdownMenu.Content align="end" class="w-auto min-w-40">
        <DropdownMenu.Group>
          <DropdownMenu.Item onSelect={() => (ui.openFolderDialog = true)}>
            <FolderOpenIcon />
            Open Folder…
          </DropdownMenu.Item>
          <DropdownMenu.Item onSelect={() => void openTerminalAtRoot()}>
            <SquareTerminalIcon />
            Open in Terminal
          </DropdownMenu.Item>
          <DropdownMenu.Item onSelect={collapseAll}>
            <ChevronsDownUpIcon />
            Collapse Folders
          </DropdownMenu.Item>
          <DropdownMenu.Item onSelect={selectAllVisible}>
            <CopyIcon />
            Select All
          </DropdownMenu.Item>
        </DropdownMenu.Group>
      </DropdownMenu.Content>
    </DropdownMenu.Root>
  </div>

  <div
    class="flex shrink-0 items-center gap-1.5 border-b border-border/50 px-2.5 py-1 text-[11px] text-muted-foreground"
    title={rootDisplay || rootDir}
  >
    <FolderOpenIcon class="size-3.5 shrink-0" />
    <span class="min-w-0 flex-1 truncate font-mono">{rootDisplay || rootDir}</span>
    <Button
      size="icon-xs"
      variant="ghost"
      class="size-7 md:size-6"
      aria-label="Open folder"
      title="Open another folder"
      onclick={() => (ui.openFolderDialog = true)}
    >
      <FolderOpenIcon />
    </Button>
  </div>

  {#if selectedCount > 1}
    <div
      class="flex shrink-0 flex-wrap items-center gap-1 border-b border-border/60 bg-muted/30 px-2 py-1.5"
      role="toolbar"
      aria-label="Selection actions"
    >
      <Badge variant="secondary" class="px-1.5 py-0 text-[10px] font-medium">
        {selectedCount} selected
      </Badge>
      <div class="ml-auto flex items-center gap-0.5">
        <Button size="icon-xs" variant="ghost" title="Copy" aria-label="Copy selected" onclick={() => setClipboard('copy')}>
          <CopyIcon />
        </Button>
        <Button size="icon-xs" variant="ghost" title="Cut" aria-label="Cut selected" onclick={() => setClipboard('cut')}>
          <ScissorsIcon />
        </Button>
        <Button
          size="icon-xs"
          variant="ghost"
          title="Paste into current folder"
          aria-label="Paste"
          disabled={!clipboard || clipboard.paths.length === 0}
          onclick={() => void pasteInto(targetDir())}
        >
          <UploadIcon class="rotate-180" />
        </Button>
        <Button size="icon-xs" variant="ghost" title="Delete" aria-label="Delete selected" onclick={requestDeleteSelection}>
          <Trash2Icon />
        </Button>
        <Button size="icon-xs" variant="ghost" title="Clear selection" aria-label="Clear selection" onclick={clearSelection}>
          <XIcon />
        </Button>
      </div>
    </div>
  {/if}

  {#if treeError}
    <div class="shrink-0 p-2">
      <Alert variant="destructive" class="px-2.5 py-2">
        <AlertTitle class="text-xs">File action failed</AlertTitle>
        <AlertDescription class="text-[11px]">
          <span class="break-words">{treeError}</span>
          <button
            type="button"
            class="ml-2 underline underline-offset-2 hover:text-foreground"
            onclick={() => (treeError = '')}>Dismiss</button
          >
        </AlertDescription>
      </Alert>
    </div>
  {/if}

  {#if uploads.length > 0}
    <div class="max-h-44 shrink-0 overflow-y-auto border-b border-border/60 bg-muted/15 p-2" aria-label="Upload queue">
      {#each uploads as item (item.id)}
        <div class="mb-2 rounded-md border border-border/60 bg-background/70 p-2 last:mb-0">
          <div class="flex items-center gap-1.5 text-[11px]">
            <span class="min-w-0 flex-1 truncate font-medium" title={item.file.name}>{item.file.name}</span>
            <span class="shrink-0 text-muted-foreground">
              {item.status === 'queued' ? 'Queued' : item.status === 'uploading' ? `${uploadPercent(item.loaded, item.total)}%` : item.status === 'done' ? 'Done' : item.status === 'cancelled' ? 'Cancelled' : 'Failed'}
            </span>
            {#if item.status === 'queued' || item.status === 'uploading'}
              <Button size="icon-xs" variant="ghost" aria-label="Cancel upload" title="Cancel upload" onclick={() => cancelUpload(item)}>
                <XIcon />
              </Button>
            {:else}
              <Button size="icon-xs" variant="ghost" aria-label="Dismiss upload" title="Dismiss" onclick={() => dismissUpload(item)}>
                <XIcon />
              </Button>
            {/if}
          </div>
          <div class="mt-1 truncate font-mono text-[10px] text-muted-foreground" title={item.dir}>{item.dir}</div>
          <Progress
            class="mt-1.5 h-1"
            value={item.status === 'uploading' && item.total <= 0 ? null : uploadPercent(item.loaded, item.total)}
          />
          {#if item.error}
            <p class="mt-1 break-words text-[11px] text-destructive" role="alert">{item.error}</p>
          {/if}
        </div>
      {/each}
    </div>
  {/if}

  <ContextMenu.Root>
    <ContextMenu.Trigger>
      {#snippet child({ props })}
        <div
          {...props}
          bind:this={treeEl}
          class="relative min-h-0 flex-1 overflow-y-auto px-1 py-1 outline-none {dragActive
            ? 'bg-primary/5'
            : ''}"
          role="tree"
          aria-label="Workspace files"
          tabindex="-1"
          onkeydown={onTreeKeydown}
          onclick={onTreeClick}
          oncontextmenucapture={onTreeContextMenuCapture}
          ondragenter={onTreeDragEnter}
          ondragover={(event) => {
            if (hasFiles(event)) {
              event.preventDefault();
              if (!dropRow) dragActive = true;
            }
          }}
          ondragleave={onTreeDragLeave}
          ondrop={(event) => {
            dropRow = null;
            void handleDrop(event);
          }}
        >
    {#if loadingRoot}
      <div class="flex items-center gap-2 px-2 py-3 text-xs text-muted-foreground">
        <Spinner />
        Loading files…
      </div>
    {:else if !entriesByDir[rootDir]}
      <Empty.Root class="p-4">
        <Empty.Header>
          <Empty.Media variant="icon">
            <FolderIcon />
          </Empty.Media>
          <Empty.Title>Explorer unavailable</Empty.Title>
          <Empty.Description>Could not read the workspace folder.</Empty.Description>
        </Empty.Header>
        <Empty.Content>
          <Button size="sm" variant="outline" onclick={() => void refreshAll()}>
            <RefreshCwIcon data-icon="inline-start" />
            Retry
          </Button>
        </Empty.Content>
      </Empty.Root>
    {:else if rows.length === 0 && !creating}
      <Empty.Root class="p-4">
        <Empty.Header>
          <Empty.Media variant="icon">
            <FolderOpenIcon />
          </Empty.Media>
          <Empty.Title>Empty workspace</Empty.Title>
          <Empty.Description>Create a file or drop files here to upload them.</Empty.Description>
        </Empty.Header>
        <Empty.Content class="flex-row justify-center gap-2">
          <Button size="sm" variant="secondary" onclick={() => beginCreate('file')}>
            <FilePlusIcon data-icon="inline-start" />
            New File
          </Button>
          <Button size="sm" variant="outline" onclick={() => fileInput?.click()}>
            <UploadIcon data-icon="inline-start" />
            Upload
          </Button>
        </Empty.Content>
      </Empty.Root>
    {:else}
      {#each rows as row (row.kind === 'entry' ? row.entry.path : `__create-${row.dir}`)}
        {#if row.kind === 'create'}
          <div
            class="flex h-9 items-center gap-1.5 rounded-md px-2 text-xs text-foreground ring-1 ring-inset ring-primary/60 bg-primary/5 md:h-7"
            style="padding-left: {0.5 + row.depth * 0.9}rem"
          >
            <span class="size-4 shrink-0" aria-hidden="true"></span>
            <span class="flex size-4 shrink-0 items-center justify-center text-muted-foreground">
              {#if creating?.kind === 'folder'}
                <FolderIcon class="size-4" />
              {:else}
                <FileIcon class="size-4" />
              {/if}
            </span>
            {#if creating}
              <Input
                class="h-7 min-w-0 flex-1 rounded-sm px-1 py-0 text-xs md:h-6"
                aria-label={creating.kind === 'folder' ? 'New folder name' : 'New file name'}
                data-create-name=""
                placeholder={creating.kind === 'folder' ? 'Folder name…' : 'File name…'}
                bind:value={creating.value}
                autofocus
                onkeydown={(event) => {
                  if (event.key === 'Enter') {
                    event.preventDefault();
                    void commitCreate();
                  } else if (event.key === 'Escape') {
                    event.preventDefault();
                    creating = null;
                  }
                }}
                onblur={() => void commitCreate()}
              />
            {/if}
          </div>
        {:else}
          {@const entry = row.entry}
          {@const isSelected = selected.has(entry.path)}
          {@const isActiveFile = !entry.is_dir && activeDocPath === entry.path}
          {@const git = gitForPath(entry.path)}
          <div
            data-path={entry.path}
            role="treeitem"
            aria-level={row.depth + 1}
            aria-expanded={entry.is_dir ? !!expanded[entry.path] : undefined}
            aria-selected={isSelected}
            tabindex={activePath === entry.path ? 0 : -1}
            title={entry.path}
            style="padding-left: {0.5 + row.depth * 0.9}rem"
            class="group/row relative flex h-9 select-none items-center gap-1.5 overflow-hidden rounded-md px-1.5 text-xs outline-none transition-colors focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring md:h-7 {isSelected
              ? 'bg-accent text-accent-foreground'
              : 'text-foreground/90 hover:bg-muted/50'} {isActiveFile
              ? 'before:absolute before:inset-y-1 before:left-0 before:w-0.5 before:rounded-full before:bg-primary'
              : ''} {dropRow === entry.path && entry.is_dir ? 'ring-1 ring-inset ring-primary' : ''}"
            onclick={(event) =>
              void handleRowClick(entry, {
                ctrlOrMeta: event.ctrlKey || event.metaKey,
                shiftKey: event.shiftKey,
              })}
            ondblclick={() => {
              if (entry.is_dir) {
                void toggleDir(entry);
              } else {
                // Double-click pins the preview tab (or opens a persistent one).
                activePath = entry.path;
                workbench.openFile(entry.path, { focus: true, pin: true });
                if (isMobile.current) ui.setSidebarCollapsed(true);
              }
            }}
            onkeydown={(event) => {
              if (event.key === 'F2') {
                event.preventDefault();
                event.stopPropagation();
                beginRename(entry);
              }
            }}
            onfocus={() => (activePath = entry.path)}
            ondragover={(event) => onRowDragOver(event, entry)}
            ondrop={(event) => {
              dropRow = entry.is_dir ? entry.path : parentPath(entry.path);
              void handleDrop(event);
            }}
          >
            <span
              class="flex size-4 shrink-0 items-center justify-center text-muted-foreground {git.ignored
                ? 'opacity-50'
                : ''}"
              aria-hidden="true"
            >
              {#if entry.is_dir}
                {#if expanded[entry.path]}
                  <ChevronDownIcon class="size-3.5" />
                {:else}
                  <ChevronRightIcon class="size-3.5" />
                {/if}
              {/if}
            </span>
            {@render rowContent(row)}
          </div>
        {/if}
      {/each}
    {/if}

    {#if dragActive}
      <div class="pointer-events-none absolute inset-1 flex items-end justify-center rounded-md border border-dashed border-primary bg-primary/10 p-3">
        <span class="rounded-md bg-background/90 px-2 py-1 text-[11px] text-foreground shadow-sm">
          Drop to upload to {dropRow ?? rootDir}
        </span>
      </div>
    {/if}
        </div>
      {/snippet}
    </ContextMenu.Trigger>

    <ContextMenu.Content class="w-auto min-w-48">
      {#if contextEntry}
        {@const entry = contextEntry}
        <ContextMenu.Group>
          <ContextMenu.Item onSelect={() => void activateEntry(entry, { focusEditor: true, pin: true })}>
            {entry.is_dir ? 'Open Folder' : 'Open'}
          </ContextMenu.Item>
          {#if entry.is_dir}
            <ContextMenu.Item onSelect={() => void openTerminalAt(entry)}>
              <SquareTerminalIcon />
              Open in Terminal
            </ContextMenu.Item>
          {:else}
            <ContextMenu.Item onSelect={() => workbench.openFile(entry.path, { side: true, focus: true })}>
              Open to the Side
            </ContextMenu.Item>
            <ContextMenu.Item onSelect={() => void downloadEntry(entry)}>
              <DownloadIcon />
              Download
            </ContextMenu.Item>
          {/if}
        </ContextMenu.Group>
        <ContextMenu.Separator />
        <ContextMenu.Group>
          <ContextMenu.Item disabled={busy} onSelect={() => void compressEntry(entry)}>
            <FileArchiveIcon />
            Compress to ZIP
          </ContextMenu.Item>
          {#if !entry.is_dir && archiveKind(entry.path)}
            <ContextMenu.Item disabled={busy} onSelect={() => void extractEntry(entry)}>
              <PackageOpenIcon />
              Extract
            </ContextMenu.Item>
          {/if}
        </ContextMenu.Group>
        <ContextMenu.Separator />
        <ContextMenu.Group>
          <ContextMenu.Item onSelect={() => beginRename(entry)}>
            <PencilIcon />
            Rename
          </ContextMenu.Item>
          <ContextMenu.Item onSelect={() => void copyPath(entry.path)}>
            <CopyIcon />
            Copy Path
          </ContextMenu.Item>
          <ContextMenu.Item
            variant="destructive"
            onSelect={() => {
              if (selected.has(entry.path) && selected.size > 1) requestDeleteSelection();
              else requestDelete([entry.path]);
            }}
          >
            <Trash2Icon />
            Delete
          </ContextMenu.Item>
        </ContextMenu.Group>
        <ContextMenu.Separator />
        <ContextMenu.Group>
          <ContextMenu.Item onSelect={() => setClipboard('copy')}>
            <CopyIcon />
            Copy
          </ContextMenu.Item>
          <ContextMenu.Item onSelect={() => setClipboard('cut')}>
            <ScissorsIcon />
            Cut
          </ContextMenu.Item>
          <ContextMenu.Item
            disabled={!clipboard || clipboard.paths.length === 0}
            onSelect={() => {
              const dir = entry.is_dir ? entry.path : parentPath(entry.path);
              void pasteInto(dir);
            }}
          >
            Paste
          </ContextMenu.Item>
        </ContextMenu.Group>
        {#if entry.is_dir}
          <ContextMenu.Separator />
          <ContextMenu.Group>
            <ContextMenu.Item onSelect={() => beginCreate('file', entry.path)}>
              <FilePlusIcon />
              New File
            </ContextMenu.Item>
            <ContextMenu.Item onSelect={() => beginCreate('folder', entry.path)}>
              <FolderPlusIcon />
              New Folder
            </ContextMenu.Item>
          </ContextMenu.Group>
        {/if}
        <ContextMenu.Separator />
        <ContextMenu.Group>
          <ContextMenu.Item onSelect={selectAllVisible}>Select All</ContextMenu.Item>
        </ContextMenu.Group>
      {:else}
        <ContextMenu.Group>
          <ContextMenu.Item onSelect={() => void openTerminalAtRoot()}>
            <SquareTerminalIcon />
            Open in Terminal
          </ContextMenu.Item>
        </ContextMenu.Group>
        <ContextMenu.Separator />
        <ContextMenu.Group>
          <ContextMenu.Item onSelect={() => beginCreate('file', targetDir())}>
            <FilePlusIcon />
            New File
          </ContextMenu.Item>
          <ContextMenu.Item onSelect={() => beginCreate('folder', targetDir())}>
            <FolderPlusIcon />
            New Folder
          </ContextMenu.Item>
        </ContextMenu.Group>
        <ContextMenu.Separator />
        <ContextMenu.Group>
          <ContextMenu.Item
            disabled={!clipboard || clipboard.paths.length === 0}
            onSelect={() => void pasteInto(targetDir())}
          >
            Paste
          </ContextMenu.Item>
          <ContextMenu.Item onSelect={() => void refreshAll()}>
            <RefreshCwIcon />
            Refresh
          </ContextMenu.Item>
          <ContextMenu.Item onSelect={selectAllVisible}>Select All</ContextMenu.Item>
        </ContextMenu.Group>
      {/if}
    </ContextMenu.Content>
  </ContextMenu.Root>
</div>

<AlertDialog.Root open={pendingDelete !== null} onOpenChange={(open) => !open && (pendingDelete = null)}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>
        Delete {pendingDelete?.length === 1 ? `“${pendingDelete[0].name}”` : `${pendingDelete?.length ?? 0} items`}?
      </AlertDialog.Title>
      <AlertDialog.Description>
        {#if pendingDelete?.some((item) => item.isDir)}
          Folders are deleted with everything inside them. This cannot be undone.
        {:else}
          This cannot be undone.
        {/if}
        {#if dirtyDeleteCount > 0}
          <span class="mt-2 block font-medium text-destructive">
            {dirtyDeleteCount} open {dirtyDeleteCount === 1 ? 'file has' : 'files have'} unsaved changes that will be lost.
          </span>
        {/if}
      </AlertDialog.Description>
    </AlertDialog.Header>
    <AlertDialog.Footer>
      <AlertDialog.Cancel>Cancel</AlertDialog.Cancel>
      <AlertDialog.Action
        class="bg-destructive text-primary-foreground hover:bg-destructive/90"
        onclick={() => void confirmDelete()}>Delete</AlertDialog.Action
      >
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>

<AlertDialog.Root open={pendingPaste !== null} onOpenChange={(open) => !open && (pendingPaste = null)}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>Overwrite existing items?</AlertDialog.Title>
      <AlertDialog.Description>
        These items already exist in the destination:
        <span class="mt-2 block break-words font-mono text-[11px] text-foreground">
          {pendingPaste?.collisions.map((p) => baseName(p)).join(', ')}
        </span>
      </AlertDialog.Description>
    </AlertDialog.Header>
    <AlertDialog.Footer>
      <AlertDialog.Cancel>Cancel</AlertDialog.Cancel>
      <Button variant="outline" size="sm" onclick={() => void confirmPaste(false)}>Skip Existing</Button>
      <AlertDialog.Action onclick={() => void confirmPaste(true)}>Overwrite</AlertDialog.Action>
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
