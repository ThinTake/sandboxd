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
    uploadFiles,
    writeFile,
    type FileEntry,
  } from '../lib/api';
  import { collectExpandedPaths } from '../lib/fileKind';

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

  async function onUpload(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const files = input.files ? Array.from(input.files) : [];
    input.value = '';
    if (files.length === 0) return;
    error = '';
    try {
      await uploadFiles(currentDir, files);
      await refreshDir(currentDir);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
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
</script>

<div class="manager">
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
  <div class="tree">
    {#each rows as { node, depth } (node.path)}
      <div
        class="row"
        class:selected={selectedPath === node.path}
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
</div>

<style>
  .manager {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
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
</style>
