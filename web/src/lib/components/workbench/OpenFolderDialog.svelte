<script lang="ts">
  import * as Dialog from '#lib/components/ui/dialog/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import { Input } from '#lib/components/ui/input/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import ArrowUpIcon from '@lucide/svelte/icons/arrow-up';
  import FolderIcon from '@lucide/svelte/icons/folder';
  import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
  import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
  import { browseWorkspaceDirs, type DirectoryListing } from '#lib/api.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';

  let value = $state('');
  let wasOpen = false;
  let confirming = $state(false);
  let browsing = $state(false);
  let listing = $state<DirectoryListing | null>(null);
  let loadingDirs = $state(false);
  let dirError = $state('');
  let dirRequest = 0;

  $effect(() => {
    const open = ui.openFolderDialog;
    if (open && !wasOpen) {
      value = workspaceStore.dir || workspaceStore.defaultDir || '';
      confirming = false;
      browsing = false;
      listing = null;
      loadingDirs = false;
      dirError = '';
      workspaceStore.clearError();
    } else if (!open && wasOpen) {
      browsing = false;
      dirRequest += 1;
      loadingDirs = false;
    }
    wasOpen = open;
  });

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (workspaceStore.switching) return;
    if (workbench.hasDirtyDocs() && !confirming) {
      confirming = true;
      return;
    }
    const ok = await workspaceStore.switchTo(value);
    if (ok) ui.openFolderDialog = false;
  }

  async function loadDirs(path: string) {
    const seq = ++dirRequest;
    loadingDirs = true;
    dirError = '';
    try {
      const next = await browseWorkspaceDirs(path);
      if (seq !== dirRequest) return;
      listing = next;
    } catch (err) {
      if (seq !== dirRequest) return;
      const message = err instanceof Error ? err.message : String(err);
      if (path && path !== workspaceStore.dir) {
        try {
          const fallback = await browseWorkspaceDirs(workspaceStore.dir);
          if (seq !== dirRequest) return;
          listing = fallback;
          dirError = '';
          return;
        } catch {
          // fall through with the original error
        }
      }
      dirError = message;
    } finally {
      if (seq === dirRequest) loadingDirs = false;
    }
  }

  function openPicker() {
    browsing = true;
    confirming = false;
    dirError = '';
    const start = value.trim() || workspaceStore.dir;
    void loadDirs(start);
  }

  function selectCurrentDir() {
    if (!listing) return;
    value = listing.path;
    browsing = false;
    confirming = false;
    workspaceStore.clearError();
  }
</script>

<Dialog.Root bind:open={() => ui.openFolderDialog, (open) => (ui.openFolderDialog = open)}>
  <Dialog.Content class="sm:max-w-md">
    {#if browsing}
      <div>
        <Dialog.Header>
          <Dialog.Title>Choose Folder</Dialog.Title>
          <Dialog.Description>
            Browse folders available to the agent and select one to open as the workspace.
          </Dialog.Description>
        </Dialog.Header>
        <div class="mt-4 space-y-2">
          <div class="flex items-center gap-2">
            <code
              class="min-w-0 flex-1 break-all rounded-md border border-border/60 bg-muted/30 px-2 py-1.5 text-[11px]"
              aria-live="polite">{listing?.path || '…'}</code
            >
            <Button
              type="button"
              size="icon-sm"
              variant="outline"
              aria-label="Parent folder"
              title="Parent folder"
              disabled={!listing?.parent || loadingDirs}
              onclick={() => listing?.parent && void loadDirs(listing.parent)}
            >
              <ArrowUpIcon />
            </Button>
            <Button
              type="button"
              size="icon-sm"
              variant="outline"
              aria-label="Refresh folders"
              title="Refresh"
              disabled={loadingDirs || !listing}
              onclick={() => listing && void loadDirs(listing.path)}
            >
              <RefreshCwIcon />
            </Button>
          </div>
          {#if listing?.shortcuts?.length}
            <div class="flex flex-wrap gap-1.5" aria-label="Quick locations">
              {#each listing.shortcuts as shortcut (shortcut.path)}
                <Button
                  type="button"
                  size="xs"
                  variant={shortcut.path === listing.path ? 'secondary' : 'outline'}
                  onclick={() => void loadDirs(shortcut.path)}
                >
                  {shortcut.label}
                </Button>
              {/each}
            </div>
          {/if}
          {#if dirError}
            <p class="break-words text-[11px] text-destructive" role="alert">{dirError}</p>
          {/if}
          <div
            class="h-56 overflow-y-auto rounded-md border border-border/70 bg-background/50 p-1"
            aria-label="Folders"
          >
            {#if loadingDirs && !listing}
              <div class="flex items-center gap-2 px-2 py-6 text-xs text-muted-foreground">
                <Spinner />
                Loading folders…
              </div>
            {:else if listing && listing.directories.length === 0}
              <p class="px-2 py-6 text-center text-xs text-muted-foreground">No subfolders</p>
            {:else if listing}
              {#each listing.directories as dir (dir.path)}
                <button
                  type="button"
                  class="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-60"
                  disabled={loadingDirs}
                  onclick={() => void loadDirs(dir.path)}
                >
                  <FolderIcon class="size-4 shrink-0 text-muted-foreground" />
                  <span class="truncate">{dir.name}</span>
                </button>
              {/each}
            {/if}
          </div>
          {#if loadingDirs && listing}
            <div class="flex items-center gap-1.5 text-[11px] text-muted-foreground">
              <Spinner class="size-3" />
              Loading…
            </div>
          {/if}
        </div>
        <Dialog.Footer class="mt-4">
          <Button type="button" variant="outline" onclick={() => (browsing = false)}>Back</Button>
          <Button type="button" disabled={!listing || loadingDirs} onclick={selectCurrentDir}>
            Use This Folder
          </Button>
        </Dialog.Footer>
      </div>
    {:else}
      <form onsubmit={submit}>
        <Dialog.Header>
          <Dialog.Title>Open Folder</Dialog.Title>
          <Dialog.Description>
            Switch the web UI workspace directory. Files, Git, and new terminals use this folder;
            the choice and open tabs are saved on the agent home for other devices and restarts.
          </Dialog.Description>
        </Dialog.Header>
        <div class="mt-4 space-y-2">
          <label for="open-folder-input" class="block text-xs font-medium">Directory path</label>
          <div class="flex gap-2">
            <Input
              id="open-folder-input"
              class="min-w-0 flex-1"
              bind:value
              placeholder="/workspace"
              spellcheck="false"
              autocomplete="off"
              disabled={workspaceStore.switching}
              aria-invalid={workspaceStore.error ? true : undefined}
            />
            <Button
              type="button"
              variant="outline"
              aria-label="Browse folders"
              disabled={workspaceStore.switching}
              onclick={openPicker}
            >
              <FolderOpenIcon data-icon="inline-start" />
              Browse…
            </Button>
          </div>
          <p class="text-[11px] text-muted-foreground">
            Current: <code class="break-all">{workspaceStore.dir || '—'}</code>
          </p>
          {#if confirming}
            <p class="text-[11px] text-destructive" role="alert">
              Unsaved editor changes will be discarded when switching folders. Click again to
              discard them and open the folder.
            </p>
          {/if}
          {#if workspaceStore.error}
            <p class="break-words text-[11px] text-destructive" role="alert">{workspaceStore.error}</p>
          {/if}
        </div>
        <Dialog.Footer class="mt-4">
          <Button
            type="button"
            variant="outline"
            disabled={workspaceStore.switching}
            onclick={() => (ui.openFolderDialog = false)}
          >
            Cancel
          </Button>
          <Button type="submit" disabled={workspaceStore.switching || !value.trim()}>
            {#if workspaceStore.switching}
              <Spinner data-icon="inline-start" />
            {/if}
            {workspaceStore.switching
              ? 'Opening…'
              : confirming
                ? 'Discard & Open'
                : 'Open Folder'}
          </Button>
        </Dialog.Footer>
      </form>
    {/if}
  </Dialog.Content>
</Dialog.Root>
