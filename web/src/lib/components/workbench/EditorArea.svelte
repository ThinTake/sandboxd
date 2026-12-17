<script lang="ts">
  import { tick } from 'svelte';
  import { HorizonLayout, type Id } from 'horizon-layout';
  import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Empty from '#lib/components/ui/empty/index.js';
  import Columns2Icon from '@lucide/svelte/icons/columns-2';
  import EllipsisIcon from '@lucide/svelte/icons/ellipsis';
  import FileTextIcon from '@lucide/svelte/icons/file-text';
  import Rows2Icon from '@lucide/svelte/icons/rows-2';
  import SquareTerminalIcon from '@lucide/svelte/icons/square-terminal';
  import XIcon from '@lucide/svelte/icons/x';
  import { LAYOUT_OPTIONS } from '#lib/workspace/layout.js';
  import { terminals } from '#lib/state/terminals.svelte.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';

  function syncFocusNow(target: EventTarget | null) {
    if (!(target instanceof Element)) return;
    const groupEl = target.closest('.horizon-layout-tabgroup');
    if (!groupEl) return;
    const viewEl = groupEl.querySelector('[data-view-id]');
    const viewId = viewEl?.getAttribute('data-view-id');
    if (!viewId) return;
    const fromTabBar = !!target.closest('.horizon-layout-tabgroup__tab-bar');
    workbench.noteFocusedView(viewId, fromTabBar);
  }

  function scheduleSync(target: EventTarget | null) {
    void tick().then(() => syncFocusNow(target));
  }

  function onPointerDown(event: PointerEvent) {
    syncFocusNow(event.target);
  }

  // Double-clicking a file tab pins a single-click preview tab.
  function onDoubleClick(event: MouseEvent) {
    const target = event.target as Element | null;
    if (!target || target.closest('.horizon-layout-tabgroup__tab-controls')) return;
    const tab = target.closest('.horizon-layout-tabgroup__tab');
    if (!tab) return;
    const group = tab.closest('.horizon-layout-tabgroup');
    const viewId = group?.querySelector('[data-view-id]')?.getAttribute('data-view-id');
    if (!viewId) return;
    workbench.noteGroupActiveView(viewId);
    workbench.pinView(viewId);
  }

  function onFocusIn(event: FocusEvent) {
    syncFocusNow(event.target);
    scheduleSync(event.target);
  }

  async function newTerminal() {
    ui.setTerminalPanelOpen(true);
    await terminals.create();
  }
</script>

{#snippet groupControls(activeViewId: Id)}
  <DropdownMenu.Root>
    <DropdownMenu.Trigger>
      {#snippet child({ props })}
        <Button
          {...props}
          size="icon-xs"
          variant="ghost"
          class="size-5 rounded-sm text-muted-foreground hover:text-foreground"
          aria-label="Editor group actions"
          title="Editor group actions"
        >
          <EllipsisIcon />
        </Button>
      {/snippet}
    </DropdownMenu.Trigger>
    <DropdownMenu.Content align="end" class="w-auto min-w-44">
      <DropdownMenu.Group>
        <DropdownMenu.Item onSelect={() => workbench.splitActiveView(activeViewId, 'right')}>
          <Columns2Icon />
          Split Right
        </DropdownMenu.Item>
        <DropdownMenu.Item onSelect={() => workbench.splitActiveView(activeViewId, 'down')}>
          <Rows2Icon />
          Split Down
        </DropdownMenu.Item>
      </DropdownMenu.Group>
      <DropdownMenu.Separator />
      <DropdownMenu.Group>
        <DropdownMenu.Item onSelect={() => workbench.tryCloseView(activeViewId)}>
          <XIcon />
          Close Tab
        </DropdownMenu.Item>
      </DropdownMenu.Group>
    </DropdownMenu.Content>
  </DropdownMenu.Root>
{/snippet}

<div
  class="editor-area relative flex h-full min-h-0 flex-col overflow-hidden bg-background"
  onpointerdowncapture={onPointerDown}
  onfocusincapture={onFocusIn}
  onclickcapture={(event) => scheduleSync(event.target)}
  onkeydowncapture={(event) => scheduleSync(event.target)}
  ondblclickcapture={onDoubleClick}
>
  {#if workbench.config.root}
    <HorizonLayout
      bind:config={workbench.config}
      views={workbench.views}
      minWidthRatio={LAYOUT_OPTIONS.minWidthRatio}
      minHeightRatio={LAYOUT_OPTIONS.minHeightRatio}
      maxDepth={LAYOUT_OPTIONS.maxDepth}
      showSplitRatio
      tabgroupControls={[groupControls]}
      onPopoutBlocked={() => {}}
    />
  {:else}
    <div class="flex h-full items-center justify-center p-6">
      <Empty.Root class="max-w-md">
        <Empty.Header>
          <Empty.Media variant="icon">
            <FileTextIcon />
          </Empty.Media>
          <Empty.Title>No file open</Empty.Title>
          <Empty.Description>
            Pick a file in the Files sidebar to open it here. Drag tabs to split the editor,
            or use the tab menu for Split Right / Split Down.
          </Empty.Description>
        </Empty.Header>
        <Empty.Content class="flex-row flex-wrap justify-center gap-2">
          <Button size="sm" variant="secondary" onclick={() => ui.openSidebarTab('files')}>
            <FileTextIcon data-icon="inline-start" />
            Browse Files
          </Button>
          <Button size="sm" variant="outline" onclick={() => void newTerminal()}>
            <SquareTerminalIcon data-icon="inline-start" />
            New Terminal
          </Button>
        </Empty.Content>
      </Empty.Root>
    </div>
  {/if}
</div>
