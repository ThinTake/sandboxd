<script lang="ts">
  import * as Dialog from '#lib/components/ui/dialog/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import { Input } from '#lib/components/ui/input/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';

  let value = $state('');
  let wasOpen = false;
  let confirming = $state(false);

  $effect(() => {
    const open = ui.openFolderDialog;
    if (open && !wasOpen) {
      value = workspaceStore.dir || workspaceStore.defaultDir || '';
      confirming = false;
      workspaceStore.clearError();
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
</script>

<Dialog.Root bind:open={() => ui.openFolderDialog, (open) => (ui.openFolderDialog = open)}>
  <Dialog.Content class="sm:max-w-md">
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
        <Input
          id="open-folder-input"
          bind:value
          placeholder="/workspace"
          spellcheck="false"
          autocomplete="off"
          disabled={workspaceStore.switching}
          aria-invalid={workspaceStore.error ? true : undefined}
        />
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
  </Dialog.Content>
</Dialog.Root>
