<script lang="ts">
  import { onMount } from 'svelte';
  import {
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

  function handleRowClick(node: Node) {
    if (node.is_dir) {
      void toggle(node);
    } else {
      currentDir = parentPath(node.path);
      onSelect(node.path);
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

  async function newFile() {
    const name = window.prompt(
      'New file name (subfolder paths like sub/dir/file.txt are created automatically):',
    );
    if (!name?.trim()) return;
    error = '';
    try {
      const path = joinPath(currentDir, name.trim());
      await writeFile(path, '');
      await refreshDir(currentDir);
      onSelect(path);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  async function newFolder() {
    const name = window.prompt('New folder name:');
    if (!name?.trim()) return;
    error = '';
    try {
      await mkdir(joinPath(currentDir, name.trim()));
      await refreshDir(currentDir);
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
</script>

<div
  class="manager"
  role="region"
  aria-label="File manager"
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
  <div class="tree">
    {#each rows as { node, depth } (node.path)}
      <div
        class="row"
        class:selected={selectedPath === node.path}
        class:drop-target={dragActive && dropRow === node.path && node.is_dir}
        data-drop-path={node.path}
        data-drop-is-dir={node.is_dir ? 'true' : 'false'}
        style="padding-left: {0.35 + depth * 1.1}rem"
        role="button"
        tabindex="0"
        title={node.path}
        onclick={() => handleRowClick(node)}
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
  </div>
  {#if dragActive}
    <div class="drop-overlay" aria-hidden="true">
      <span class="drop-label">Drop to upload to {dropDir}</span>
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
