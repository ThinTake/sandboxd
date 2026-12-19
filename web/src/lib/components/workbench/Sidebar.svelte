<script lang="ts">
  import * as Tabs from '#lib/components/ui/tabs/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import ActivityIcon from '@lucide/svelte/icons/activity';
  import BoxIcon from '@lucide/svelte/icons/box';
  import CpuIcon from '@lucide/svelte/icons/cpu';
  import FilesIcon from '@lucide/svelte/icons/files';
  import FolderIcon from '@lucide/svelte/icons/folder';
  import GitBranchIcon from '@lucide/svelte/icons/git-branch';
  import PanelLeftIcon from '@lucide/svelte/icons/panel-left';
  import SettingsIcon from '@lucide/svelte/icons/settings';
  import { baseName } from '#lib/fileKind.js';
  import Explorer from './Explorer.svelte';
  import GitPanel from './GitPanel.svelte';
  import MonitorPanel from './MonitorPanel.svelte';
  import ProcessPanel from './ProcessPanel.svelte';
  import SettingsPanel from './SettingsPanel.svelte';
  import { ui, type SidebarTab } from '#lib/state/ui.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';
</script>

<Tabs.Root
  bind:value={() => ui.sidebarTab, (value) => ui.openSidebarTab(value as SidebarTab)}
  class="flex h-full min-h-0 w-full flex-col gap-0 bg-sidebar text-sidebar-foreground"
>
  <div
    class="hidden h-9 shrink-0 items-center gap-1.5 border-b border-sidebar-border bg-sidebar px-1.5 md:flex"
  >
    <Button
      size="icon-xs"
      variant="ghost"
      class="size-6 shrink-0"
      aria-label="Hide sidebar"
      title="Toggle sidebar (Ctrl+B)"
      onclick={() => ui.toggleSidebar()}
    >
      <PanelLeftIcon />
    </Button>
    <span class="flex size-5 shrink-0 items-center justify-center rounded bg-primary/15 text-primary">
      <BoxIcon class="size-3.5" />
    </span>
    <span class="shrink-0 text-sm font-semibold tracking-tight">sandboxd</span>
    <div
      class="ml-auto flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
      title={workspaceStore.dir}
    >
      <FolderIcon class="size-3.5 shrink-0" />
      <span class="truncate">{workspaceStore.dir ? baseName(workspaceStore.dir) || workspaceStore.dir : 'workspace'}</span>
    </div>
  </div>
  <Tabs.List
    class="grid h-11 w-full shrink-0 grid-cols-5 items-stretch gap-0 rounded-none border-b border-sidebar-border bg-sidebar p-0 md:h-9"
  >
    <Tabs.Trigger
      value="files"
      title="Files"
      aria-label="Files"
      class="flex h-full items-center justify-center rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <FilesIcon class="size-4" />
    </Tabs.Trigger>
    <Tabs.Trigger
      value="git"
      title="Source Control"
      aria-label="Source Control"
      class="flex h-full items-center justify-center rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <GitBranchIcon class="size-4" />
    </Tabs.Trigger>
    <Tabs.Trigger
      value="monitor"
      title="Monitor"
      aria-label="Monitor"
      class="flex h-full items-center justify-center rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <ActivityIcon class="size-4" />
    </Tabs.Trigger>
    <Tabs.Trigger
      value="processes"
      title="Processes"
      aria-label="Processes"
      class="flex h-full items-center justify-center rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <CpuIcon class="size-4" />
    </Tabs.Trigger>
    <Tabs.Trigger
      value="settings"
      title="Settings"
      aria-label="Settings"
      class="flex h-full items-center justify-center rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <SettingsIcon class="size-4" />
    </Tabs.Trigger>
  </Tabs.List>

  <Tabs.Content value="files" class="min-h-0 flex-1 overflow-hidden">
    <Explorer />
  </Tabs.Content>
  <Tabs.Content value="git" class="min-h-0 flex-1 overflow-hidden">
    <GitPanel active={ui.sidebarTab === 'git' && !ui.sidebarCollapsed} />
  </Tabs.Content>
  <Tabs.Content value="monitor" class="min-h-0 flex-1 overflow-hidden">
    <MonitorPanel active={ui.sidebarTab === 'monitor' && !ui.sidebarCollapsed} />
  </Tabs.Content>
  <Tabs.Content value="processes" class="min-h-0 flex-1 overflow-hidden">
    <ProcessPanel active={ui.sidebarTab === 'processes' && !ui.sidebarCollapsed} />
  </Tabs.Content>
  <Tabs.Content value="settings" class="min-h-0 flex-1 overflow-hidden">
    <SettingsPanel active={ui.sidebarTab === 'settings' && !ui.sidebarCollapsed} />
  </Tabs.Content>
</Tabs.Root>
