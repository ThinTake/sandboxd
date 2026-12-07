<script lang="ts">
  import { onMount, tick } from 'svelte';
  import {
    ApiError,
    copyFile,
    deleteFile,
    downloadFile,
    joinPath,
    listFiles,
    mkdir,
    parentPath,
    renameFile,
    uploadFileWithProgress,
    writeFile,
    type FileEntry,
  } from '../lib/api';
  import { collectExpandedPaths, formatSize as formatBytes } from '../lib/fileKind';
  import {
    baseNamePath,
    isSameOrDescendantPath,
    nextSelection,
    normalizeRect,
    pathsIntersectingBand,
    type RectLike,
  } from '../lib/selection';
  import { joinDropPath, resolveDropDir, uploadPercent } from '../lib/upload';

  let {
    selectedPath = null,
    onSelect,
    onFileRenamed = undefined,
    onFileDeleted = undefined,
  }: {
    selectedPath?: string | null;
    onSelect: (path: string | null) => void;
    // Editor-tab sync after a successful rename/delete (App forwards to
    // FileEditor). Optional: without them, selection falls back to the
    // old onSelect behaviour below.
    onFileRenamed?: (from: string, to: string) => void;
    onFileDeleted?: (path: string, isDir: boolean) => void;
  } = $props();

  interface Node extends FileEntry {
    expanded: boolean;
    loaded: boolean;
    children: Node[];
  }

  let roots = $state<Node[]>([]);
  let rootPath = $state('.');
  let currentDir = $state('.');
  let error = $state('');
  let busy = $state(false);
  let fileInput = $state<HTMLInputElement | null>(null);
  let treeEl = $state<HTMLDivElement | null>(null);
  let contextMenuEl = $state<HTMLDivElement | null>(null);

  // --- Multi-selection, clipboard, context menu, rubber band --------------
  // selectedPaths is always replaced (never mutated in place) so Svelte
  // reactivity sees every change. anchorPath is the last plain/ctrl click
  // (shift-click ranges are computed from it and never move it).
  let selectedPaths = $state<Set<string>>(new Set());
  let anchorPath = $state<string | null>(null);
  let clipboard = $state<{ paths: string[]; mode: 'copy' | 'cut' } | null>(null);
  let contextMenu =
    $state<{ x: number; y: number; path: string | null; isDir: boolean } | null>(null);
  let band = $state<{ left: number; top: number; width: number; height: number } | null>(null);

  // In-progress rubber-band drag (non-reactive; `band` carries rendering).
  let bandDrag: {
    pointerId: number;
    startClientX: number;
    startClientY: number;
    ctrlOrMeta: boolean;
    prior: Set<string>;
    moved: boolean;
  } | null = null;

  const selectedCount = $derived(selectedPaths.size);

  // --- Upload queue -------------------------------------------------------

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

  let uploads = $state<UploadItem[]>([]);
  let uploadRunning = $state(false);
  let nextUploadId = 1;
  // Not reactive: only touched imperatively while its XHR is in flight.
  const uploadControllers = new Map<number, AbortController>();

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

  // Sequential runner: one XHR at a time, the next item starts when the
  // previous one finishes (done, error or cancelled).
  async function runUploads() {
    if (uploadRunning) return;
    uploadRunning = true;
    try {
      for (;;) {
        const item = uploads.find((entry) => entry.status === 'queued');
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
            // The upload succeeded; a tree refresh failure must not turn
            // it into an error (the next refresh picks the file up).
          }
        }
      }
    } finally {
      uploadRunning = false;
    }
  }

  function cancelUpload(item: UploadItem) {
    if (item.status === 'queued') {
      item.status = 'cancelled';
    } else if (item.status === 'uploading') {
      uploadControllers.get(item.id)?.abort();
    }
  }

  function dismissUpload(item: UploadItem) {
    if (item.status === 'queued' || item.status === 'uploading') return;
    uploads = uploads.filter((entry) => entry.id !== item.id);
  }

  function uploadStatusLabel(item: UploadItem): string {
    switch (item.status) {
      case 'queued':
        return 'Queued';
      case 'uploading':
        return 'Uploading';
      case 'done':
        return 'Done';
      case 'error':
        return 'Error';
      case 'cancelled':
        return 'Cancelled';
    }
  }

  function uploadBarWidth(item: UploadItem): number {
    // Indeterminate bar while uploading without a computable total.
    if (item.status === 'uploading' && item.total <= 0) return 35;
    return uploadPercent(item.loaded, item.total);
  }

  function uploadPercentLabel(item: UploadItem): string {
    if (item.status === 'uploading' && item.total <= 0) return '…';
    return `${uploadPercent(item.loaded, item.total)}%`;
  }

  // --- Drag and drop ------------------------------------------------------

  let dragDepth = $state(0);
  let dropDir = $state('');
  let dropRow = $state('');
  const dragActive = $derived(dragDepth > 0);

  function hasFiles(event: DragEvent): boolean {
    const types = event.dataTransfer?.types;
    return types ? Array.from(types).includes('Files') : false;
  }

  function updateDropTarget(event: DragEvent) {
    const row = ((event.target as HTMLElement | null)?.closest?.(
      '[data-drop-path]',
    ) ?? null) as HTMLElement | null;
    const path = row?.dataset.dropPath ?? '';
    const isDir = row?.dataset.dropIsDir === 'true';
    dropRow = row ? path : '';
    dropDir = resolveDropDir(row ? { path, isDir } : null, currentDir);
  }

  function resetDrag() {
    dragDepth = 0;
    dropDir = '';
    dropRow = '';
  }

  function onDragEnter(event: DragEvent) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    dragDepth += 1;
    updateDropTarget(event);
  }

  function onDragOver(event: DragEvent) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy';
    updateDropTarget(event);
  }

  function onDragLeave(event: DragEvent) {
    if (!hasFiles(event)) return;
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0) resetDrag();
  }

  async function onDrop(event: DragEvent) {
    if (!hasFiles(event)) return;
    event.preventDefault();
    const targetDir = dropDir || currentDir;
    const dataTransfer = event.dataTransfer;
    // The DataTransfer is only readable during the event, so capture
    // everything synchronously before awaiting the directory walk.
    const items = dataTransfer ? Array.from(dataTransfer.items) : [];
    const files = dataTransfer ? Array.from(dataTransfer.files) : [];
    resetDrag();

    let entries: { file: File; dir: string }[] = [];
    if (
      items.some(
        (item) => item.kind === 'file' && typeof item.webkitGetAsEntry === 'function',
      )
    ) {
      entries = await collectDroppedEntries(items, targetDir);
    }
    if (entries.length === 0) {
      entries = files.map((file) => ({ file, dir: targetDir }));
    }
    enqueueUploads(entries);
  }

  /**
   * Walk dropped files/directories with webkitGetAsEntry so a folder drop
   * uploads every file under it, preserving the relative subdirectory
   * (`dir = join(dropDir, relativeSubdir)`). The server's PathGuard still
   * resolves every destination path.
   */
  async function collectDroppedEntries(
    items: DataTransferItem[],
    dir: string,
  ): Promise<{ file: File; dir: string }[]> {
    // Entries must be obtained synchronously, before the first await.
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

  function toNode(entry: FileEntry): Node {
    return { ...entry, expanded: false, loaded: false, children: [] };
  }

  interface Row {
    node: Node;
    depth: number;
  }

  function flatten(nodes: Node[], depth: number, out: Row[]) {
    for (const node of nodes) {
      out.push({ node, depth });
      if (node.is_dir && node.expanded && node.loaded) {
        flatten(node.children, depth + 1, out);
      }
    }
  }

  const rows = $derived.by<Row[]>(() => {
    const out: Row[] = [];
    flatten(roots, 0, out);
    return out;
  });

  function findNode(nodes: Node[], path: string): Node | null {
    for (const node of nodes) {
      if (node.path === path) return node;
      if (node.is_dir && node.loaded) {
        const found = findNode(node.children, path);
        if (found) return found;
      }
    }
    return null;
  }

  async function loadDir(path: string): Promise<Node[]> {
    const listing = await listFiles(path);
    if (path === '.') {
      rootPath = listing.path;
      currentDir = listing.path;
    }
    return listing.entries.map(toNode);
  }

  async function refreshDir(dir: string) {
    if (dir === rootPath || dir === '.') {
      // Preserve expansion state (by path) for directories that are still
      // present and were expanded before the refresh. Preorder, so each
      // parent is re-expanded (and loaded) before its children are sought.
      const expandedBefore = collectExpandedPaths(roots);
      roots = await loadDir('.');
      for (const path of expandedBefore) {
        const node = findNode(roots, path);
        if (node?.is_dir) await expand(node);
      }
      return;
    }
    const node = findNode(roots, dir);
    if (node) {
      // Same preservation for the refreshed subtree, plus mark the
      // refreshed directory expanded — otherwise creating an item in a
      // collapsed current folder leaves it (and the folder's previously
      // expanded subfolders) hidden after the refresh.
      const expandedBefore = collectExpandedPaths(node.children);
      node.children = await loadDir(dir);
      node.loaded = true;
      node.expanded = true;
      for (const path of expandedBefore) {
        const descendant = findNode(roots, path);
        if (descendant?.is_dir) await expand(descendant);
      }
    } else {
      await refreshDir(rootPath);
    }
  }

  async function expand(node: Node) {
    if (!node.loaded) {
      node.children = await loadDir(node.path);
      node.loaded = true;
    }
    node.expanded = true;
  }

  async function toggle(node: Node) {
    error = '';
    try {
      if (node.expanded) {
        node.expanded = false;
      } else {
        await expand(node);
      }
      currentDir = node.path;
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  // Plain click keeps the original activation; ctrl/cmd toggles and
  // shift ranges do not activate (see lib/selection.ts nextSelection).
  function handleRowClick(
    node: Node,
    modifiers?: { ctrlOrMeta?: boolean; shiftKey?: boolean },
  ) {
    const result = nextSelection({
      visiblePaths: rows.map((row) => row.node.path),
      selected: selectedPaths,
      anchor: anchorPath,
      clicked: node.path,
      ctrlOrMeta: modifiers?.ctrlOrMeta ?? false,
      shiftKey: modifiers?.shiftKey ?? false,
    });
    selectedPaths = result.selected;
    anchorPath = result.anchor;
    if (!result.activate) return;
    if (node.is_dir) {
      void toggle(node);
    } else {
      currentDir = parentPath(node.path);
      onSelect(node.path);
    }
  }

  function selectAllVisible() {
    const paths = rows.map((row) => row.node.path);
    selectedPaths = new Set(paths);
    anchorPath = paths[0] ?? null;
  }

  function clearSelection() {
    selectedPaths = new Set();
    anchorPath = null;
  }

  /** Rewrite a path after a rename, including descendants of a renamed dir. */
  function remapPath(path: string, from: string, to: string): string {
    if (path === from) return to;
    if (isSameOrDescendantPath(from, path)) {
      const rest = path.slice(from.replace(/[\\/]+$/, '').length);
      return `${to.replace(/[\\/]+$/, '')}${rest}`;
    }
    return path;
  }

  function remapSelection(from: string, to: string) {
    if (selectedPaths.size > 0) {
      selectedPaths = new Set(Array.from(selectedPaths, (p) => remapPath(p, from, to)));
    }
    if (anchorPath !== null) anchorPath = remapPath(anchorPath, from, to);
    if (clipboard) {
      clipboard = {
        ...clipboard,
        paths: clipboard.paths.map((p) => remapPath(p, from, to)),
      };
    }
  }

  /** Drop deleted paths (and anything under a deleted dir) from selection/clipboard. */
  function pruneAfterDelete(deleted: { path: string; isDir: boolean }[]) {
    const gone = (p: string) =>
      deleted.some((d) => (d.isDir ? isSameOrDescendantPath(d.path, p) : d.path === p));
    if (selectedPaths.size > 0) {
      selectedPaths = new Set(Array.from(selectedPaths).filter((p) => !gone(p)));
    }
    if (anchorPath !== null && gone(anchorPath)) anchorPath = null;
    if (clipboard) {
      const paths = clipboard.paths.filter((p) => !gone(p));
      clipboard = paths.length > 0 ? { ...clipboard, paths } : null;
    }
  }

  function setClipboard(mode: 'copy' | 'cut') {
    if (selectedPaths.size === 0) return;
    clipboard = { paths: Array.from(selectedPaths), mode };
  }

  function errorSummary(prefix: string, errors: string[]): string {
    if (errors.length === 0) return '';
    return errors.length === 1
      ? `${prefix}: ${errors[0]}`
      : `${prefix}: ${errors[0]} — and ${errors.length - 1} more failed`;
  }

  async function pasteInto(targetDir: string) {
    if (!clipboard || clipboard.paths.length === 0) return;
    const clip = clipboard;
    const failures: string[] = [];
    const failedSources: string[] = [];
    const succeededDestinations: string[] = [];
    const succeededSources: string[] = [];
    const sourceParents = new Set<string>();

    error = '';
    for (const source of clip.paths) {
      // Cut+paste of a folder together with its contents: descendants of
      // an already-moved source travelled with it, so skip them quietly.
      if (
        clip.mode === 'cut' &&
        succeededSources.some((done) => done !== source && isSameOrDescendantPath(done, source))
      ) {
        continue;
      }
      sourceParents.add(parentPath(source));
      const dest = joinPath(targetDir, baseNamePath(source));
      const fail = (message: string) => {
        failures.push(`${baseNamePath(source)}: ${message}`);
        failedSources.push(source);
      };
      // Never paste a path into itself or a directory into its own
      // descendant (the backend copy/rename guards enforce this too).
      if (dest === source || isSameOrDescendantPath(source, targetDir)) {
        fail('cannot paste a folder into itself');
        continue;
      }
      try {
        if (clip.mode === 'copy') {
          try {
            await copyFile(source, dest);
          } catch (err) {
            if (!(err instanceof ApiError) || err.status !== 409) throw err;
            if (!window.confirm(`"${baseNamePath(dest)}" already exists. Overwrite?`)) {
              fail('destination exists, skipped');
              continue;
            }
            await copyFile(source, dest, true);
          }
        } else {
          try {
            await renameFile(source, dest);
          } catch (err) {
            if (!(err instanceof ApiError) || err.status !== 409) throw err;
            if (!window.confirm(`"${baseNamePath(dest)}" already exists. Overwrite?`)) {
              fail('destination exists, skipped');
              continue;
            }
            await deleteFile(dest, true);
            await renameFile(source, dest);
          }
          // Editor-tab sync, same callback as the row rename button.
          if (onFileRenamed) {
            onFileRenamed(source, dest);
          } else if (selectedPath === source) {
            onSelect(dest);
          }
        }
        succeededDestinations.push(dest);
        succeededSources.push(source);
      } catch (err) {
        fail(err instanceof Error ? err.message : String(err));
      }
    }

    // Refresh source parents (cut) and the target directory.
    const refreshErrors: string[] = [];
    const dirsToRefresh = new Set<string>([...sourceParents, targetDir]);
    for (const dir of dirsToRefresh) {
      try {
        await refreshDir(dir);
      } catch (err) {
        refreshErrors.push(err instanceof Error ? err.message : String(err));
      }
    }

    // Clipboard retention: copy stays for repeat pastes; cut clears only
    // on full success, otherwise it keeps just the failed sources to retry.
    if (clip.mode === 'cut') {
      clipboard =
        failedSources.length === 0 ? null : { paths: failedSources, mode: 'cut' };
    }

    // Selection: prefer the pasted destinations still present in the tree;
    // otherwise prune anything that no longer exists (vanished cut sources).
    const stillThere = (p: string) => findNode(roots, p) !== null;
    const pastedVisible = succeededDestinations.filter(stillThere);
    if (pastedVisible.length > 0) {
      selectedPaths = new Set(pastedVisible);
      anchorPath = pastedVisible[0];
    } else {
      selectedPaths = new Set(Array.from(selectedPaths).filter(stillThere));
      if (anchorPath !== null && !stillThere(anchorPath)) anchorPath = null;
    }

    const allErrors = [...failures, ...refreshErrors];
    if (allErrors.length > 0) {
      error = errorSummary(clip.mode === 'copy' ? 'Copy failed' : 'Move failed', allErrors);
    }
  }

  async function deleteSelection() {
    const targets = Array.from(selectedPaths)
      .map((path) => findNode(roots, path))
      .filter((node): node is Node => node !== null)
      .map((node) => ({ path: node.path, isDir: node.is_dir, name: node.name }));
    if (targets.length === 0) return;

    const names = targets.map((t) => t.name);
    let listing = names.slice(0, 3).join(', ');
    if (names.length > 3) listing += `, and ${names.length - 3} more`;
    if (listing.length > 120) listing = `${listing.slice(0, 117)}…`;
    const ok = window.confirm(
      targets.length === 1
        ? targets[0].isDir
          ? `Delete folder "${targets[0].name}" and everything inside it?`
          : `Delete "${targets[0].name}"?`
        : `Delete ${targets.length} items? (${listing})`,
    );
    if (!ok) return;

    error = '';
    const failures: string[] = [];
    const deleted: { path: string; isDir: boolean }[] = [];
    for (const target of targets) {
      // A descendant of an already-deleted folder is gone with it; skip
      // quietly instead of recording a spurious 404 for it.
      if (
        deleted.some(
          (d) => d.isDir && d.path !== target.path && isSameOrDescendantPath(d.path, target.path),
        )
      ) {
        continue;
      }
      try {
        await deleteFile(target.path, target.isDir);
        deleted.push({ path: target.path, isDir: target.isDir });
        // Editor-tab sync, same callback as the row delete button.
        if (onFileDeleted) {
          onFileDeleted(target.path, target.isDir);
        } else if (!target.isDir && selectedPath === target.path) {
          onSelect(null);
        }
      } catch (err) {
        failures.push(
          `${target.name}: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }

    const refreshErrors: string[] = [];
    for (const dir of new Set(deleted.map((d) => parentPath(d.path)))) {
      try {
        await refreshDir(dir);
      } catch (err) {
        refreshErrors.push(err instanceof Error ? err.message : String(err));
      }
    }
    pruneAfterDelete(deleted);

    const allErrors = [...failures, ...refreshErrors];
    if (allErrors.length > 0) error = errorSummary('Delete failed', allErrors);
  }

  // --- Rubber-band drag selection -------------------------------------------
  // Pointer-down on empty tree space starts a band; row pointer-downs are
  // ignored here (they click-select/activate as usual), and OS file
  // drag-and-drop uploads use HTML5 drag events, a separate event family
  // that this never intercepts.

  function onTreePointerDown(event: PointerEvent) {
    if (event.button !== 0 || !treeEl) return;
    const target = event.target as HTMLElement | null;
    if (target?.closest('.row')) return;
    bandDrag = {
      pointerId: event.pointerId,
      startClientX: event.clientX,
      startClientY: event.clientY,
      ctrlOrMeta: event.ctrlKey || event.metaKey,
      prior: new Set(selectedPaths),
      moved: false,
    };
    try {
      treeEl.setPointerCapture(event.pointerId);
    } catch {
      // Capture is an enhancement; window-level moves still track via the
      // tree handlers as long as the pointer stays over the manager.
    }
  }

  function onTreePointerMove(event: PointerEvent) {
    if (!bandDrag || event.pointerId !== bandDrag.pointerId || !treeEl) return;
    const dx = Math.abs(event.clientX - bandDrag.startClientX);
    const dy = Math.abs(event.clientY - bandDrag.startClientY);
    if (Math.max(dx, dy) < 4) {
      band = null;
      return;
    }
    bandDrag.moved = true;
    const treeRect = treeEl.getBoundingClientRect();
    const viewportBand = normalizeRect(
      bandDrag.startClientX,
      bandDrag.startClientY,
      event.clientX,
      event.clientY,
    );
    band = {
      left: viewportBand.left - treeRect.left + treeEl.scrollLeft,
      top: viewportBand.top - treeRect.top + treeEl.scrollTop,
      width: viewportBand.right - viewportBand.left,
      height: viewportBand.bottom - viewportBand.top,
    };
    const rowRects: { path: string; rect: RectLike }[] = [];
    for (const el of Array.from(treeEl.querySelectorAll<HTMLElement>('.row'))) {
      const path = el.dataset.dropPath;
      if (!path) continue;
      const rect = el.getBoundingClientRect();
      rowRects.push({
        path,
        rect: { left: rect.left, top: rect.top, right: rect.right, bottom: rect.bottom },
      });
    }
    const hit = pathsIntersectingBand(viewportBand, rowRects);
    selectedPaths = bandDrag.ctrlOrMeta
      ? new Set([...bandDrag.prior, ...hit])
      : new Set(hit);
    anchorPath = hit[0] ?? (bandDrag.ctrlOrMeta ? anchorPath : null);
  }

  function endBandDrag(event: PointerEvent, cancelled: boolean) {
    if (!bandDrag || event.pointerId !== bandDrag.pointerId) return;
    const wasDrag = bandDrag.moved;
    bandDrag = null;
    band = null;
    if (treeEl) {
      try {
        treeEl.releasePointerCapture(event.pointerId);
      } catch {
        // Already released.
      }
    }
    // A press that never became a drag (<4px) on empty space clears
    // selection and resets the current directory to the workspace root.
    if (!cancelled && !wasDrag) {
      clearSelection();
      currentDir = rootPath;
    }
  }

  // --- Context menu ----------------------------------------------------------

  function closeContextMenu() {
    contextMenu = null;
  }

  async function onContextMenu(event: MouseEvent) {
    event.preventDefault();
    const target = event.target as HTMLElement | null;
    const rowEl = target?.closest?.('[data-drop-path]') as HTMLElement | null;
    const path = rowEl?.dataset.dropPath ?? null;
    const isDir = rowEl?.dataset.dropIsDir === 'true';
    if (path !== null && !selectedPaths.has(path)) {
      // Standard file-manager behaviour: right-clicking an unselected row
      // selects only it (no activation/expand).
      selectedPaths = new Set([path]);
      anchorPath = path;
    } else if (path === null) {
      // Background click: operations from this menu target the workspace
      // root, so the current-directory label should agree.
      currentDir = rootPath;
    }
    const x = Math.max(0, Math.min(event.clientX, window.innerWidth - 240));
    const y = Math.max(0, Math.min(event.clientY, window.innerHeight - 360));
    contextMenu = { x, y, path, isDir };
    // Re-clamp against the rendered menu's real size.
    await tick();
    const rect = contextMenuEl?.getBoundingClientRect();
    if (rect && contextMenu) {
      contextMenu = {
        ...contextMenu,
        x: Math.max(0, Math.min(contextMenu.x, window.innerWidth - rect.width - 8)),
        y: Math.max(0, Math.min(contextMenu.y, window.innerHeight - rect.height - 8)),
      };
    }
  }

  function contextTargetDir(): string {
    if (!contextMenu?.path) return rootPath;
    return contextMenu.isDir ? contextMenu.path : parentPath(contextMenu.path);
  }

  function menuNode(): Node | null {
    return contextMenu?.path ? findNode(roots, contextMenu.path) : null;
  }

  async function openContextTarget() {
    const node = menuNode();
    closeContextMenu();
    if (!node) return;
    if (node.is_dir) {
      // Open (unlike plain click) never collapses an expanded folder.
      error = '';
      try {
        if (!node.expanded) await expand(node);
        currentDir = node.path;
      } catch (err) {
        error = err instanceof Error ? err.message : String(err);
      }
    } else {
      currentDir = parentPath(node.path);
      onSelect(node.path);
    }
  }

  async function copyContextPath() {
    const path = contextMenu?.path;
    closeContextMenu();
    if (!path) return;
    try {
      await navigator.clipboard.writeText(path);
    } catch {
      // Clipboard API unavailable/rejected: silently ignore per spec.
    }
  }

  // --- Keyboard (scoped to the manager root) ---------------------------------

  function handleManagerKeydown(event: KeyboardEvent) {
    const target = event.target as HTMLElement | null;
    if (
      target?.closest('input, textarea, select, [contenteditable]') ||
      target?.isContentEditable
    ) {
      return;
    }
    const mod = event.ctrlKey || event.metaKey;
    const key = event.key.toLowerCase();
    if (mod && key === 'a') {
      if (rows.length === 0) return;
      event.preventDefault();
      selectAllVisible();
    } else if (mod && key === 'c') {
      if (selectedPaths.size === 0) return;
      event.preventDefault();
      setClipboard('copy');
    } else if (mod && key === 'x') {
      if (selectedPaths.size === 0) return;
      event.preventDefault();
      setClipboard('cut');
    } else if (mod && key === 'v') {
      if (!clipboard || clipboard.paths.length === 0) return;
      event.preventDefault();
      void pasteInto(currentDir);
    } else if (event.key === 'Delete' || event.key === 'Backspace') {
      if (selectedPaths.size === 0) return;
      event.preventDefault();
      void deleteSelection();
    } else if (event.key === 'Escape' && contextMenu) {
      closeContextMenu();
    }
  }

  async function refresh() {
    error = '';
    busy = true;
    try {
      await refreshDir(currentDir === '.' ? rootPath : currentDir);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    } finally {
      busy = false;
    }
  }

  async function newFile(dir: string = currentDir) {
    const name = window.prompt(
      'New file name (subfolder paths like sub/dir/file.txt are created automatically):',
    );
    if (!name?.trim()) return;
    error = '';
    try {
      const path = joinPath(dir, name.trim());
      await writeFile(path, '');
      await refreshDir(dir);
      onSelect(path);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  async function newFolder(dir: string = currentDir) {
    const name = window.prompt('New folder name:');
    if (!name?.trim()) return;
    error = '';
    try {
      await mkdir(joinPath(dir, name.trim()));
      await refreshDir(dir);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  function onUpload(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const files = input.files ? Array.from(input.files) : [];
    input.value = '';
    enqueueUploads(files.map((file) => ({ file, dir: currentDir })));
  }

  async function renameNode(node: Node) {
    const name = window.prompt('Rename to:', node.name);
    if (!name || !name.trim() || name.trim() === node.name) return;
    // A bare name renames within the same directory; a path is used as-is.
    const to =
      name.includes('/') || name.includes('\\')
        ? name.trim()
        : joinPath(parentPath(node.path), name.trim());
    error = '';
    try {
      await renameFile(node.path, to);
      // Let App/FileEditor retarget any open tab (incl. tabs under a
      // renamed directory) instead of leaving a stale-path tab behind.
      if (onFileRenamed) {
        onFileRenamed(node.path, to);
      } else if (selectedPath === node.path) {
        onSelect(to);
      }
      remapSelection(node.path, to);
      await refreshDir(parentPath(node.path));
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  async function deleteNode(node: Node) {
    const ok = window.confirm(
      node.is_dir
        ? `Delete folder "${node.name}" and everything inside it?`
        : `Delete "${node.name}"?`,
    );
    if (!ok) return;
    error = '';
    try {
      await deleteFile(node.path, node.is_dir);
      // Let App/FileEditor close any open tab for this path (or, for a
      // directory, under it) — the confirm above already covered it.
      if (onFileDeleted) {
        onFileDeleted(node.path, node.is_dir);
      } else if (!node.is_dir && selectedPath === node.path) {
        onSelect(null);
      }
      pruneAfterDelete([{ path: node.path, isDir: node.is_dir }]);
      await refreshDir(parentPath(node.path));
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  async function downloadNode(node: Node) {
    error = '';
    try {
      const blob = await downloadFile(node.path);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = node.name;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  function formatSize(node: Node): string {
    if (node.is_dir) return '';
    if (node.size < 1024) return `${node.size} B`;
    if (node.size < 1024 * 1024) return `${(node.size / 1024).toFixed(1)} KiB`;
    return `${(node.size / (1024 * 1024)).toFixed(1)} MiB`;
  }

  onMount(async () => {
    try {
      roots = await loadDir('.');
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  });

  // Guard the whole window while file drags are in progress so dropping
  // outside the manager cannot make the browser navigate to/open the file.
  onMount(() => {
    const guardDrag = (event: DragEvent) => {
      if (hasFiles(event)) event.preventDefault();
    };
    window.addEventListener('dragover', guardDrag);
    window.addEventListener('drop', guardDrag);
    return () => {
      window.removeEventListener('dragover', guardDrag);
      window.removeEventListener('drop', guardDrag);
    };
  });

  // Context-menu dismissal: pointerdown outside the menu, Escape (also
  // handled scoped in handleManagerKeydown), and window resize. Tree
  // scroll closes it via the tree's onscroll handler.
  onMount(() => {
    const onPointerDown = (event: PointerEvent) => {
      if (!contextMenu) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest('.context-menu')) return;
      closeContextMenu();
    };
    const onResize = () => closeContextMenu();
    const onKeydown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') closeContextMenu();
    };
    window.addEventListener('pointerdown', onPointerDown);
    window.addEventListener('resize', onResize);
    window.addEventListener('keydown', onKeydown);
    return () => {
      window.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('resize', onResize);
      window.removeEventListener('keydown', onKeydown);
    };
  });
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  class="manager"
  role="region"
  aria-label="File manager"
  oncontextmenu={onContextMenu}
  onkeydown={handleManagerKeydown}
  ondragenter={onDragEnter}
  ondragover={onDragOver}
  ondragleave={onDragLeave}
  ondrop={onDrop}
>
  <div class="toolbar">
    <span class="title">Files</span>
    <button type="button" title="Refresh" onclick={() => void refresh()} disabled={busy}>↻</button>
    <button type="button" title="New file in current folder" onclick={() => void newFile()}>New file</button>
    <button type="button" title="New folder in current folder" onclick={() => void newFolder()}>New folder</button>
    <button type="button" title="Upload to current folder" onclick={() => fileInput?.click()}>Upload</button>
    <input type="file" multiple hidden bind:this={fileInput} onchange={onUpload} />
  </div>
  <div class="current" title={currentDir}>{currentDir}</div>
  {#if selectedCount >= 1}
    <div class="selection-bar" role="toolbar" aria-label="Selection actions">
      <span class="selection-count">{selectedCount} selected</span>
      <button type="button" onclick={() => setClipboard('copy')}>Copy</button>
      <button type="button" onclick={() => setClipboard('cut')}>Cut</button>
      <button
        type="button"
        disabled={!clipboard || clipboard.paths.length === 0}
        onclick={() => void pasteInto(currentDir)}>Paste</button
      >
      <button type="button" onclick={() => void deleteSelection()}>Delete</button>
      <button type="button" title="Clear selection" onclick={clearSelection}>✕</button>
    </div>
  {/if}
  {#if error}
    <p class="error" role="alert">{error}</p>
  {/if}
  {#if uploads.length > 0}
    <div class="uploads" aria-label="Upload queue">
      {#each uploads as item (item.id)}
        <div class="upload" class:upload-failed={item.status === 'error'}>
          <div class="upload-head">
            <span class="upload-name" title={item.file.name}>{item.file.name}</span>
            <span class="upload-status">{uploadStatusLabel(item)}</span>
            {#if item.status === 'queued' || item.status === 'uploading'}
              <button type="button" title="Cancel upload" onclick={() => cancelUpload(item)}>Cancel</button>
            {:else}
              <button type="button" title="Dismiss" onclick={() => dismissUpload(item)}>×</button>
            {/if}
          </div>
          <div class="upload-dir" title={item.dir}>{item.dir}</div>
          <div
            class="upload-bar"
            class:indeterminate={item.status === 'uploading' && item.total <= 0}
            role="progressbar"
            aria-valuemin="0"
            aria-valuemax="100"
            aria-valuenow={uploadPercent(item.loaded, item.total)}
          >
            <div class="upload-bar-fill" style="width: {uploadBarWidth(item)}%"></div>
          </div>
          <div class="upload-meta">
            <span>{uploadPercentLabel(item)}</span>
            <span>{formatBytes(item.loaded)} / {item.total > 0 ? formatBytes(item.total) : '?'}</span>
          </div>
          {#if item.error}
            <p class="upload-error" role="alert">{item.error}</p>
          {/if}
        </div>
      {/each}
    </div>
  {/if}
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div
    class="tree"
    bind:this={treeEl}
    onpointerdown={onTreePointerDown}
    onpointermove={onTreePointerMove}
    onpointerup={(e) => endBandDrag(e, false)}
    onpointercancel={(e) => endBandDrag(e, true)}
    onscroll={closeContextMenu}
  >
    {#each rows as { node, depth } (node.path)}
      <div
        class="row"
        class:selected={selectedPath === node.path}
        class:multi-selected={selectedPaths.has(node.path)}
        class:drop-target={dragActive && dropRow === node.path && node.is_dir}
        data-drop-path={node.path}
        data-drop-is-dir={node.is_dir ? 'true' : 'false'}
        style="padding-left: {0.35 + depth * 1.1}rem"
        role="button"
        tabindex="0"
        title={node.path}
        onclick={(e) =>
          handleRowClick(node, { ctrlOrMeta: e.ctrlKey || e.metaKey, shiftKey: e.shiftKey })}
        onkeydown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            handleRowClick(node);
          }
        }}
      >
        <span class="twisty">{node.is_dir ? (node.expanded ? '▾' : '▸') : ''}</span>
        <span class="icon">{node.is_dir ? '📁' : '📄'}</span>
        <span class="name">{node.name}</span>
        <span class="size">{formatSize(node)}</span>
        <span class="actions">
          {#if !node.is_dir}
            <button
              type="button"
              title="Download"
              onclick={(e) => {
                e.stopPropagation();
                void downloadNode(node);
              }}>⬇</button
            >
          {/if}
          <button
            type="button"
            title="Rename"
            onclick={(e) => {
              e.stopPropagation();
              void renameNode(node);
            }}>✎</button
          >
          <button
            type="button"
            title="Delete"
            onclick={(e) => {
              e.stopPropagation();
              void deleteNode(node);
            }}>×</button
          >
        </span>
      </div>
    {/each}
    {#if rows.length === 0}
      <p class="muted">Empty folder.</p>
    {/if}
    {#if band}
      <div
        class="band"
        aria-hidden="true"
        style="left: {band.left}px; top: {band.top}px; width: {band.width}px; height: {band.height}px"
      ></div>
    {/if}
  </div>
  {#if dragActive}
    <div class="drop-overlay" aria-hidden="true">
      <span class="drop-label">Drop to upload to {dropDir}</span>
    </div>
  {/if}
  {#if contextMenu}
    <div
      class="context-menu"
      role="menu"
      aria-label="File actions"
      bind:this={contextMenuEl}
      style="left: {contextMenu.x}px; top: {contextMenu.y}px"
    >
      {#if contextMenu.path}
        <button type="button" role="menuitem" onclick={openContextTarget}>Open</button>
        {#if !contextMenu.isDir && selectedCount <= 1}
          <button
            type="button"
            role="menuitem"
            onclick={() => {
              const node = menuNode();
              closeContextMenu();
              if (node) void downloadNode(node);
            }}>Download</button
          >
        {/if}
        {#if selectedCount === 1}
          <button
            type="button"
            role="menuitem"
            onclick={() => {
              const node = menuNode();
              closeContextMenu();
              if (node) void renameNode(node);
            }}>Rename</button
          >
        {/if}
        <button type="button" role="menuitem" onclick={copyContextPath}>Copy path</button>
      {/if}
      <button
        type="button"
        role="menuitem"
        disabled={selectedCount === 0}
        onclick={() => {
          closeContextMenu();
          setClipboard('copy');
        }}>Copy</button
      >
      <button
        type="button"
        role="menuitem"
        disabled={selectedCount === 0}
        onclick={() => {
          closeContextMenu();
          setClipboard('cut');
        }}>Cut</button
      >
      <button
        type="button"
        role="menuitem"
        disabled={!clipboard || clipboard.paths.length === 0}
        onclick={() => {
          const dir = contextTargetDir();
          closeContextMenu();
          void pasteInto(dir);
        }}>Paste</button
      >
      <button
        type="button"
        role="menuitem"
        disabled={selectedCount === 0}
        onclick={() => {
          closeContextMenu();
          void deleteSelection();
        }}>Delete</button
      >
      <button
        type="button"
        role="menuitem"
        onclick={() => {
          const dir = contextTargetDir();
          closeContextMenu();
          void newFile(dir);
        }}>New file</button
      >
      <button
        type="button"
        role="menuitem"
        onclick={() => {
          const dir = contextTargetDir();
          closeContextMenu();
          void newFolder(dir);
        }}>New folder</button
      >
      <button
        type="button"
        role="menuitem"
        onclick={() => {
          closeContextMenu();
          selectAllVisible();
        }}>Select all</button
      >
    </div>
  {/if}
</div>

<style>
  .manager {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
    position: relative;
  }
  .toolbar {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.45rem 0.5rem;
    border-bottom: 1px solid #333;
    flex-wrap: wrap;
  }
  .toolbar .title {
    font-weight: 600;
    margin-right: auto;
  }
  .toolbar button {
    font-size: 0.78rem;
    padding: 0.25rem 0.45rem;
  }
  .current {
    padding: 0.25rem 0.55rem;
    font-size: 0.75rem;
    color: #9a9a9a;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    border-bottom: 1px solid #2a2a2a;
  }
  .error {
    color: #ff8787;
    margin: 0;
    padding: 0.4rem 0.55rem;
    font-size: 0.82rem;
  }
  .tree {
    flex: 1;
    overflow: auto;
    padding: 0.25rem 0;
    position: relative;
    user-select: none;
  }
  .selection-bar {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.35rem 0.5rem;
    border-bottom: 1px solid #2a2a2a;
    flex-wrap: wrap;
    font-size: 0.78rem;
  }
  .selection-bar button {
    font-size: 0.78rem;
    padding: 0.25rem 0.45rem;
  }
  .selection-count {
    color: #9a9a9a;
    margin-right: auto;
  }
  .band {
    position: absolute;
    z-index: 4;
    border: 1px solid #7fb0ff;
    background: rgba(76, 139, 245, 0.18);
    pointer-events: none;
  }
  .context-menu {
    position: fixed;
    z-index: 50;
    min-width: 200px;
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    padding: 0.25rem;
    background: #1e1e1e;
    border: 1px solid #444;
    border-radius: 4px;
    box-shadow: 0 8px 24px rgba(0, 0, 0, 0.5);
  }
  .context-menu button {
    text-align: left;
    background: none;
    border: none;
    color: #e0e0e0;
    padding: 0.35rem 0.5rem;
    font-size: 0.82rem;
    border-radius: 3px;
    cursor: pointer;
  }
  .context-menu button:hover:not(:disabled) {
    background: #2a2a2a;
  }
  .context-menu button:disabled {
    opacity: 0.4;
    cursor: default;
  }
  .row {
    display: flex;
    align-items: center;
    gap: 0.3rem;
    padding-top: 0.18rem;
    padding-bottom: 0.18rem;
    padding-right: 0.4rem;
    cursor: pointer;
    font-size: 0.86rem;
    white-space: nowrap;
  }
  .row:hover {
    background: #2a2a2a;
  }
  .row.selected {
    background: #264061;
  }
  .row.multi-selected {
    background: #4a3f78;
  }
  .row.selected.multi-selected {
    background: #4a3f78;
    box-shadow: inset 3px 0 0 #7fb0ff;
  }
  .twisty {
    width: 1em;
    color: #9a9a9a;
  }
  .name {
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .size {
    margin-left: auto;
    color: #8a8a8a;
    font-size: 0.75rem;
  }
  .actions {
    display: none;
    gap: 0.15rem;
  }
  .row:hover .actions {
    display: inline-flex;
  }
  .actions button {
    padding: 0 0.3rem;
    font-size: 0.78rem;
  }
  .muted {
    color: #9a9a9a;
    padding: 0.5rem;
  }
  .uploads {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    padding: 0.4rem 0.5rem;
    max-height: 40%;
    overflow: auto;
    border-bottom: 1px solid #2a2a2a;
  }
  .upload {
    border: 1px solid #333;
    border-radius: 3px;
    padding: 0.3rem 0.4rem;
    font-size: 0.76rem;
    background: #1d1d1d;
  }
  .upload-failed {
    border-color: #6b2a2a;
  }
  .upload-head {
    display: flex;
    align-items: center;
    gap: 0.4rem;
  }
  .upload-name {
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .upload-status {
    margin-left: auto;
    color: #9a9a9a;
    white-space: nowrap;
  }
  .upload-head button {
    font-size: 0.72rem;
    padding: 0 0.3rem;
  }
  .upload-dir {
    color: #8a8a8a;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: 0.7rem;
  }
  .upload-bar {
    height: 5px;
    margin: 0.25rem 0;
    background: #333;
    border-radius: 3px;
    overflow: hidden;
  }
  .upload-bar-fill {
    height: 100%;
    background: #4c8bf5;
    transition: width 0.15s linear;
  }
  .upload-bar.indeterminate .upload-bar-fill {
    animation: upload-indeterminate 1.1s ease-in-out infinite;
  }
  @keyframes upload-indeterminate {
    0% {
      margin-left: -35%;
    }
    100% {
      margin-left: 100%;
    }
  }
  .upload-meta {
    display: flex;
    justify-content: space-between;
    color: #8a8a8a;
    font-size: 0.7rem;
  }
  .upload-error {
    color: #ff8787;
    margin: 0.2rem 0 0;
    font-size: 0.72rem;
    white-space: normal;
  }
  .row.drop-target {
    outline: 1px dashed #4c8bf5;
    outline-offset: -1px;
    background: #1f3350;
  }
  .drop-overlay {
    position: absolute;
    inset: 0;
    z-index: 5;
    pointer-events: none;
    display: flex;
    align-items: center;
    justify-content: center;
    background: rgba(20, 40, 70, 0.45);
    border: 2px dashed #4c8bf5;
    border-radius: 4px;
  }
  .drop-label {
    padding: 0.5rem 0.8rem;
    background: #14233a;
    border: 1px solid #4c8bf5;
    border-radius: 4px;
    color: #dbe9ff;
    font-size: 0.85rem;
    max-width: 90%;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
