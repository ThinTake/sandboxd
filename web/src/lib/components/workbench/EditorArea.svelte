<script lang="ts">
  import { tick } from 'svelte';
  import { toast } from 'svelte-sonner';
  import { HorizonLayout, findTabGroup, type Id } from 'horizon-layout';
  import * as ContextMenu from '#lib/components/ui/context-menu/index.js';
  import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Empty from '#lib/components/ui/empty/index.js';
  import Columns2Icon from '@lucide/svelte/icons/columns-2';
  import Columns2PlusLeftIcon from '@lucide/svelte/icons/columns-2-plus-left';
  import Columns2PlusRightIcon from '@lucide/svelte/icons/columns-2-plus-right';
  import CopyIcon from '@lucide/svelte/icons/copy';
  import EllipsisIcon from '@lucide/svelte/icons/ellipsis';
  import FileTextIcon from '@lucide/svelte/icons/file-text';
  import PinIcon from '@lucide/svelte/icons/pin';
  import PinOffIcon from '@lucide/svelte/icons/pin-off';
  import Rows2Icon from '@lucide/svelte/icons/rows-2';
  import SquareTerminalIcon from '@lucide/svelte/icons/square-terminal';
  import XIcon from '@lucide/svelte/icons/x';
  import { joinPath } from '#lib/api.js';
  import { relativePath } from '#lib/fileKind.js';
  import { LAYOUT_OPTIONS, closeTargets } from '#lib/workspace/layout.js';
  import { terminals } from '#lib/state/terminals.svelte.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';
  import { workspaceStore } from '#lib/state/workspace.svelte.js';

  let tabMenu = $state<{ viewId: string; x: number; y: number } | null>(null);

  const menuViewId = $derived(tabMenu?.viewId ?? null);
  const menuTab = $derived(menuViewId ? workbench.tabViews[menuViewId] : undefined);
  const menuDoc = $derived(menuViewId ? workbench.docForView(menuViewId) : null);
  const menuPath = $derived.by(() => {
    const doc = menuDoc;
    if (!doc) return null;
    if (doc.kind === 'git-diff') {
      const rel = doc.diff?.relPath;
      if (!rel) return null;
      return workspaceStore.dir ? joinPath(workspaceStore.dir, rel) : rel;
    }
    return doc.path;
  });
  const menuRelativePath = $derived.by(() => {
    const doc = menuDoc;
    if (!doc) return null;
    if (doc.kind === 'git-diff') return doc.diff?.relPath || null;
    return relativePath(doc.path, workspaceStore.dir);
  });
  const menuGroup = $derived(menuViewId ? findTabGroup(workbench.config, menuViewId) : undefined);
  const menuClose = $derived.by(() => {
    const group = menuGroup;
    const viewId = menuViewId;
    if (!group || !viewId) return { left: false, others: false, right: false };
    const isPinned = (id: string) => !!workbench.tabViews[id]?.pinned;
    return {
      left: closeTargets(group.tabs, viewId, 'left', isPinned).length > 0,
      others: closeTargets(group.tabs, viewId, 'others', isPinned).length > 0,
      right: closeTargets(group.tabs, viewId, 'right', isPinned).length > 0,
    };
  });
  const menuAnchor = $derived.by(() => {
    if (!tabMenu) return null;
    const { x, y } = tabMenu;
    return { getBoundingClientRect: () => new DOMRect(x, y, 0, 0) };
  });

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

  function scheduleNormalizePinned() {
    void tick().then(() => workbench.normalizePinnedTabs());
  }

  function onKeyDown(event: KeyboardEvent) {
    scheduleSync(event.target);
    if (event.target instanceof Element && event.target.closest('.horizon-layout-tabgroup__tab-bar')) {
      scheduleNormalizePinned();
    }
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

  function onContextMenu(event: MouseEvent) {
    if (!(event.target instanceof Element)) return;
    const tab = event.target.closest('.horizon-layout-tabgroup__tab');
    if (!tab) return;
    const group = tab.closest('.horizon-layout-tabgroup');
    if (!group) return;
    const tabs = Array.from(
      group.querySelectorAll('.horizon-layout-tabgroup__tabs > .horizon-layout-tabgroup__tab'),
    );
    const index = tabs.indexOf(tab);
    if (index < 0) return;
    const activeViewId = group.querySelector('[data-view-id]')?.getAttribute('data-view-id');
    if (!activeViewId) return;
    const viewId = findTabGroup(workbench.config, activeViewId)?.tabs[index];
    if (!viewId || !workbench.tabViews[viewId]) return;
    event.preventDefault();
    event.stopPropagation();
    tabMenu = { viewId, x: event.clientX, y: event.clientY };
  }

  // Dismiss when another context menu (editor, terminal, sidebar) is opened.
  function onWindowContextMenu(event: MouseEvent) {
    if (event.defaultPrevented || !tabMenu) return;
    const target = event.target;
    if (target instanceof Element && target.closest('[data-slot="context-menu-content"]')) return;
    tabMenu = null;
  }

  async function copyText(text: string) {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      toast.error('Could not copy path to the clipboard');
    }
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

<svelte:window oncontextmenu={onWindowContextMenu} />

<div
  class="editor-area relative flex h-full min-h-0 flex-col overflow-hidden bg-background"
  onpointerdowncapture={onPointerDown}
  onfocusincapture={onFocusIn}
  onclickcapture={(event) => scheduleSync(event.target)}
  onkeydowncapture={onKeyDown}
  ondblclickcapture={onDoubleClick}
  oncontextmenucapture={onContextMenu}
  ondragendcapture={() => scheduleNormalizePinned()}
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

<ContextMenu.Root
  open={tabMenu !== null}
  onOpenChange={(open) => {
    if (!open) tabMenu = null;
  }}
>
  <ContextMenu.Content customAnchor={menuAnchor} class="w-auto min-w-44">
    <ContextMenu.Group>
      <ContextMenu.Item
        disabled={!menuTab}
        onSelect={() => {
          if (menuViewId) workbench.setPinned(menuViewId, !menuTab?.pinned);
        }}
      >
        {#if menuTab?.pinned}
          <PinOffIcon />
          Unpin
        {:else}
          <PinIcon />
          Pin
        {/if}
      </ContextMenu.Item>
    </ContextMenu.Group>
    <ContextMenu.Separator />
    <ContextMenu.Group>
      <ContextMenu.Item
        disabled={!menuPath}
        onSelect={() => {
          if (menuPath) void copyText(menuPath);
        }}
      >
        <CopyIcon />
        Copy Path
      </ContextMenu.Item>
      <ContextMenu.Item
        disabled={menuRelativePath === null}
        onSelect={() => {
          if (menuRelativePath !== null) void copyText(menuRelativePath);
        }}
      >
        <CopyIcon />
        Copy Relative Path
      </ContextMenu.Item>
    </ContextMenu.Group>
    <ContextMenu.Separator />
    <ContextMenu.Group>
      <ContextMenu.Item
        disabled={!menuClose.left}
        onSelect={() => {
          if (menuViewId) workbench.closeTabs(menuViewId, 'left');
        }}
      >
        <XIcon />
        Close All to the Left
      </ContextMenu.Item>
      <ContextMenu.Item
        disabled={!menuClose.others}
        onSelect={() => {
          if (menuViewId) workbench.closeTabs(menuViewId, 'others');
        }}
      >
        <XIcon />
        Close All Others
      </ContextMenu.Item>
      <ContextMenu.Item
        disabled={!menuClose.right}
        onSelect={() => {
          if (menuViewId) workbench.closeTabs(menuViewId, 'right');
        }}
      >
        <XIcon />
        Close All to the Right
      </ContextMenu.Item>
    </ContextMenu.Group>
    <ContextMenu.Separator />
    <ContextMenu.Group>
      <ContextMenu.Item
        onSelect={() => {
          if (menuViewId) workbench.splitActiveView(menuViewId, 'right');
        }}
      >
        <Columns2PlusRightIcon />
        Split Right
      </ContextMenu.Item>
      <ContextMenu.Item
        onSelect={() => {
          if (menuViewId) workbench.splitActiveView(menuViewId, 'left');
        }}
      >
        <Columns2PlusLeftIcon />
        Split Left
      </ContextMenu.Item>
    </ContextMenu.Group>
  </ContextMenu.Content>
</ContextMenu.Root>
