<script lang="ts">
  import * as AlertDialog from '#lib/components/ui/alert-dialog/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.js';
  import BoxIcon from '@lucide/svelte/icons/box';
  import FolderIcon from '@lucide/svelte/icons/folder';
  import LogOutIcon from '@lucide/svelte/icons/log-out';
  import PanelBottomIcon from '@lucide/svelte/icons/panel-bottom';
  import PanelLeftIcon from '@lucide/svelte/icons/panel-left';
  import SettingsIcon from '@lucide/svelte/icons/settings';
  import UserIcon from '@lucide/svelte/icons/user';
  import { baseName } from '#lib/fileKind.js';
  import { hasUnsavedWork, signOutAndReset } from '#lib/state/session.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';

  let confirmSignOut = $state(false);
  let signingOut = $state(false);

  function requestSignOut() {
    if (hasUnsavedWork()) confirmSignOut = true;
    else void doSignOut();
  }

  async function doSignOut() {
    signingOut = true;
    try {
      confirmSignOut = false;
      await signOutAndReset();
    } finally {
      signingOut = false;
    }
  }
</script>

<header
  class="flex h-11 shrink-0 items-center gap-1 border-b border-border/70 bg-card/70 px-1.5 md:h-10 md:gap-1.5 md:px-2"
>
  <Button
    size="icon-xs"
    variant="ghost"
    class="size-8 md:size-6"
    aria-label={ui.sidebarCollapsed ? 'Show sidebar' : 'Hide sidebar'}
    title="Toggle sidebar (Ctrl+B)"
    onclick={() => ui.toggleSidebar()}
  >
    <PanelLeftIcon />
  </Button>

  <div class="flex items-center gap-1.5 px-1">
    <span class="flex size-5 items-center justify-center rounded bg-primary/15 text-primary">
      <BoxIcon class="size-3.5" />
    </span>
    <span class="text-sm font-semibold tracking-tight">sandboxd</span>
  </div>

  <div
    class="ml-2 hidden min-w-0 items-center gap-1.5 text-xs text-muted-foreground sm:flex"
    title={workspaceStore.dir}
  >
    <FolderIcon class="size-3.5 shrink-0" />
    <span class="truncate">{workspaceStore.dir ? baseName(workspaceStore.dir) || workspaceStore.dir : 'workspace'}</span>
  </div>

  <div class="ml-auto flex shrink-0 items-center gap-1">
    <Button
      size="xs"
      variant={ui.terminalPanelOpen ? 'secondary' : 'ghost'}
      class="h-8 px-2 md:h-6"
      aria-pressed={ui.terminalPanelOpen}
      title="Toggle terminal panel (Ctrl+`)"
      onclick={() => ui.toggleTerminalPanel()}
    >
      <PanelBottomIcon data-icon="inline-start" />
      <span class="hidden md:inline">Terminal</span>
    </Button>
    <Button
      size="icon-xs"
      variant="ghost"
      class="size-8 md:size-6"
      aria-label="Open settings"
      title="Settings (Ctrl+,)"
      onclick={() => ui.openSidebarTab('settings')}
    >
      <SettingsIcon />
    </Button>

    <DropdownMenu.Root>
      <DropdownMenu.Trigger>
        {#snippet child({ props })}
          <Button
            {...props}
            size="icon-xs"
            variant="ghost"
            class="size-8 md:size-6"
            aria-label="Account menu"
            title="Account"
          >
            <UserIcon />
          </Button>
        {/snippet}
      </DropdownMenu.Trigger>
      <DropdownMenu.Content align="end" class="w-auto min-w-44">
        <DropdownMenu.Label>sandboxd session</DropdownMenu.Label>
        <DropdownMenu.Separator />
        <DropdownMenu.Group>
          <DropdownMenu.Item onSelect={requestSignOut}>
            <LogOutIcon />
            Sign out
          </DropdownMenu.Item>
        </DropdownMenu.Group>
      </DropdownMenu.Content>
    </DropdownMenu.Root>
  </div>
</header>

<AlertDialog.Root open={confirmSignOut} onOpenChange={(open) => !open && (confirmSignOut = false)}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>Sign out with unsaved changes?</AlertDialog.Title>
      <AlertDialog.Description>
        Unsaved file edits and Settings changes in this browser will be discarded. Terminal
        shells keep running on the server.
      </AlertDialog.Description>
    </AlertDialog.Header>
    <AlertDialog.Footer>
      <AlertDialog.Cancel disabled={signingOut}>Cancel</AlertDialog.Cancel>
      <AlertDialog.Action disabled={signingOut} onclick={() => void doSignOut()}>
        {signingOut ? 'Signing out…' : 'Sign Out'}
      </AlertDialog.Action>
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
