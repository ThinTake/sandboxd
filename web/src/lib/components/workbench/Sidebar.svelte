<script lang="ts">
  import * as Tabs from '#lib/components/ui/tabs/index.js';
  import ActivityIcon from '@lucide/svelte/icons/activity';
  import CpuIcon from '@lucide/svelte/icons/cpu';
  import FilesIcon from '@lucide/svelte/icons/files';
  import SettingsIcon from '@lucide/svelte/icons/settings';
  import Explorer from './Explorer.svelte';
  import MonitorPanel from './MonitorPanel.svelte';
  import ProcessPanel from './ProcessPanel.svelte';
  import SettingsPanel from './SettingsPanel.svelte';
  import { ui, type SidebarTab } from '#lib/state/ui.svelte.js';
</script>

<Tabs.Root
  bind:value={() => ui.sidebarTab, (value) => ui.openSidebarTab(value as SidebarTab)}
  class="flex h-full min-h-0 w-full flex-col gap-0 bg-sidebar text-sidebar-foreground"
>
  <Tabs.List
    class="grid h-9 w-full shrink-0 grid-cols-4 items-stretch gap-0 rounded-none border-b border-sidebar-border bg-sidebar p-0"
  >
    <Tabs.Trigger
      value="files"
      class="flex h-full items-center justify-center gap-1.5 rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-[11px] font-medium text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <FilesIcon class="size-3.5" />
      Files
    </Tabs.Trigger>
    <Tabs.Trigger
      value="monitor"
      class="flex h-full items-center justify-center gap-1.5 rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-[11px] font-medium text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <ActivityIcon class="size-3.5" />
      Monitor
    </Tabs.Trigger>
    <Tabs.Trigger
      value="processes"
      class="flex h-full min-w-0 items-center justify-center gap-1.5 rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-[11px] font-medium text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <CpuIcon class="size-3.5 shrink-0" />
      <span class="truncate">Processes</span>
    </Tabs.Trigger>
    <Tabs.Trigger
      value="settings"
      class="flex h-full items-center justify-center gap-1.5 rounded-none border-0 border-b-2 border-transparent bg-transparent px-2 text-[11px] font-medium text-muted-foreground shadow-none transition-colors hover:text-foreground data-[state=active]:border-primary data-[state=active]:bg-transparent data-[state=active]:text-foreground data-[state=active]:shadow-none"
    >
      <SettingsIcon class="size-3.5" />
      Settings
    </Tabs.Trigger>
  </Tabs.List>

  <Tabs.Content value="files" class="min-h-0 flex-1 overflow-hidden">
    <Explorer />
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
