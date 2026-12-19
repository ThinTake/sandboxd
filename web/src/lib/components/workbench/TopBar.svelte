<script lang="ts">
  import { Button } from '#lib/components/ui/button/index.js';
  import BoxIcon from '@lucide/svelte/icons/box';
  import FolderIcon from '@lucide/svelte/icons/folder';
  import PanelBottomIcon from '@lucide/svelte/icons/panel-bottom';
  import PanelLeftIcon from '@lucide/svelte/icons/panel-left';
  import SettingsIcon from '@lucide/svelte/icons/settings';
  import { baseName } from '#lib/fileKind.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';
  import AccountMenu from './AccountMenu.svelte';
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

    <AccountMenu />
  </div>
</header>
