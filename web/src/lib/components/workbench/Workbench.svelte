<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import type { PaneAPI } from 'paneforge';
  import * as Resizable from '#lib/components/ui/resizable/index.js';
  import DirtyCloseDialog from './DirtyCloseDialog.svelte';
  import EditorArea from './EditorArea.svelte';
  import Sidebar from './Sidebar.svelte';
  import StatusBar from './StatusBar.svelte';
  import TerminalPanel from './TerminalPanel.svelte';
  import TopBar from './TopBar.svelte';
  import { auth } from '#lib/state/auth.svelte.js';
  import {
    loadPersisted,
    savePersisted,
    type PersistedWorkspace,
  } from '#lib/state/persistence.js';
  import { terminals } from '#lib/state/terminals.svelte.js';
  import { ui } from '#lib/state/ui.svelte.js';
  import { isMobile } from '#lib/state/viewport.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';

  let ready = $state(false);
  let sidebarPane = $state.raw<PaneAPI | undefined>();
  let terminalPane = $state.raw<PaneAPI | undefined>();
  let saveTimer: ReturnType<typeof setTimeout> | undefined;
  let wasMobile = isMobile.current;
  let lastFocusedView: string | null = null;

  function makeSnapshot(): PersistedWorkspace {
    const wb = workbench.snapshotForSave();
    return {
      version: 1,
      layout: wb.layout,
      docs: wb.docs,
      views: wb.views,
      activeViewId: wb.activeViewId,
      terminalOrder: terminals.sessions.map((s) => s.id),
      activeTerminalId: terminals.activeId,
      ui: ui.snapshot(),
    };
  }

  function onKeydown(event: KeyboardEvent) {
    if (event.defaultPrevented) return;
    const target = event.target as HTMLElement | null;
    const inXterm = !!target?.closest('.xterm');
    const inMonaco = !!target?.closest('.monaco-editor');
    const typing = !!target?.closest('input, textarea, select, [contenteditable="true"]');
    const mod = event.ctrlKey || event.metaKey;

    if (mod && !event.altKey && event.key.toLowerCase() === 's') {
      event.preventDefault();
      if (inXterm || typing || inMonaco) return;
      const viewId = workbench.focusedViewId;
      const doc = viewId ? workbench.docForView(viewId) : null;
      if (doc?.kind === 'edit') void workbench.saveDocument(doc.id);
      return;
    }

    if (inXterm) return;

    if (mod && !event.altKey && event.key.toLowerCase() === 'b') {
      if (typing || inMonaco) return;
      event.preventDefault();
      ui.toggleSidebar();
      return;
    }

    if (mod && !event.altKey && event.key === ',') {
      event.preventDefault();
      ui.openSidebarTab('settings');
      return;
    }

    if (mod && event.code === 'Backquote') {
      event.preventDefault();
      if (event.shiftKey) {
        ui.setTerminalPanelOpen(true);
        void terminals.create();
      } else {
        ui.toggleTerminalPanel();
      }
    }
  }

  function flushSave() {
    if (saveTimer) {
      clearTimeout(saveTimer);
      saveTimer = undefined;
    }
    if (ready && auth.status === 'in') savePersisted(makeSnapshot());
  }

  onMount(() => {
    if (!workbench.restored) {
      const saved = loadPersisted();
      ui.restore(saved?.ui);
      workbench.restore(saved);
      void terminals.load(saved?.terminalOrder ?? [], saved?.activeTerminalId ?? null);
    }
    if (isMobile.current) {
      ui.setSidebarCollapsed(true);
      ui.setTerminalPanelOpen(false);
    }
    ready = true;
    window.addEventListener('keydown', onKeydown);
    window.addEventListener('pagehide', flushSave);
  });

  $effect(() => {
    if (sidebarPane) ui.attachSidebar(sidebarPane);
    if (terminalPane) ui.attachTerminal(terminalPane);
    if (!sidebarPane && !terminalPane) ui.detachPanes();
  });

  // Collapse drawers when the viewport crosses into the mobile layout.
  $effect(() => {
    const mobile = isMobile.current;
    if (mobile && !wasMobile) {
      ui.setSidebarCollapsed(true);
      ui.setTerminalPanelOpen(false);
    }
    wasMobile = mobile;
  });

  // Opening a file from the mobile drawer should reveal the editor.
  $effect(() => {
    const focused = workbench.focusedViewId;
    if (lastFocusedView === null) {
      lastFocusedView = focused;
      return;
    }
    if (focused === lastFocusedView) return;
    lastFocusedView = focused;
    if (isMobile.current && !ui.sidebarCollapsed) ui.setSidebarCollapsed(true);
  });

  onDestroy(() => {
    window.removeEventListener('keydown', onKeydown);
    window.removeEventListener('pagehide', flushSave);
    if (saveTimer) clearTimeout(saveTimer);
    ui.detachPanes();
    // Persist only while the session is still active. Explicit logout and
    // auth expiry intentionally skip this so cleared/expired state is not
    // written back over saved workspace data.
    if (ready && auth.status === 'in') savePersisted(makeSnapshot());
  });

  // Debounced persistence of layout, open documents (paths only), terminals
  // and pane sizes. Runs only after restore so defaults never overwrite
  // saved state during boot.
  $effect(() => {
    if (!ready) return;
    const data = makeSnapshot();
    if (saveTimer) clearTimeout(saveTimer);
    saveTimer = setTimeout(() => {
      if (auth.status === 'in') savePersisted(data);
    }, 250);
  });
</script>

<div class="flex h-dvh w-full flex-col overflow-hidden bg-background text-foreground">
  <TopBar />

  {#if isMobile.current}
    <div class="relative flex min-h-0 flex-1 overflow-hidden">
      <div class="min-h-0 min-w-0 flex-1">
        <EditorArea />
      </div>

      <div class="absolute inset-0 z-30 {ui.sidebarCollapsed || !ready ? 'hidden' : 'flex'}">
        <div
          class="flex h-full w-72 max-w-[85vw] flex-col border-r border-sidebar-border bg-sidebar shadow-2xl"
        >
          <Sidebar />
        </div>
        <button
          type="button"
          class="min-w-0 flex-1 bg-black/50"
          aria-label="Close sidebar"
          onclick={() => ui.setSidebarCollapsed(true)}
        ></button>
      </div>

      <div
        class="absolute inset-x-0 bottom-0 z-20 h-[55%] min-h-48 border-t border-border bg-[#111111] shadow-2xl {ui.terminalPanelOpen &&
        ready
          ? 'block'
          : 'hidden'}"
      >
        <TerminalPanel />
      </div>
    </div>
  {:else}
    <div class="min-h-0 flex-1">
      <Resizable.PaneGroup
        direction="horizontal"
        class="min-h-0"
        onLayoutChange={(layout) => ui.onSidebarLayout(layout)}
      >
        <Resizable.Pane
          bind:this={sidebarPane}
          defaultSize={ui.sidebarPct}
          minSize={14}
          maxSize={45}
          collapsible
          collapsedSize={0}
          onCollapse={() => ui.setSidebarCollapsed(true)}
          onExpand={() => ui.setSidebarCollapsed(false)}
          class="min-h-0 min-w-0 overflow-hidden"
        >
          <Sidebar />
        </Resizable.Pane>

        <Resizable.Handle
          class={ui.sidebarCollapsed ? 'pointer-events-none opacity-0' : 'cursor-col-resize'}
        />

        <Resizable.Pane defaultSize={100 - ui.sidebarPct} class="min-h-0 min-w-0 overflow-hidden">
          <Resizable.PaneGroup
            direction="vertical"
            class="min-h-0"
            onLayoutChange={(layout) => ui.onMainLayout(layout)}
          >
            <Resizable.Pane
              defaultSize={100 - ui.terminalPct}
              minSize={22}
              class="min-h-0 min-w-0 overflow-hidden"
            >
              <EditorArea />
            </Resizable.Pane>

            <Resizable.Handle
              class={ui.terminalPanelOpen ? 'cursor-row-resize' : 'pointer-events-none opacity-0'}
            />

            <Resizable.Pane
              bind:this={terminalPane}
              defaultSize={ui.terminalPct}
              minSize={12}
              maxSize={70}
              collapsible
              collapsedSize={0}
              onCollapse={() => ui.setTerminalPanelOpen(false)}
              onExpand={() => ui.setTerminalPanelOpen(true)}
              class="min-h-0 min-w-0 overflow-hidden"
            >
              <TerminalPanel />
            </Resizable.Pane>
          </Resizable.PaneGroup>
        </Resizable.Pane>
      </Resizable.PaneGroup>
    </div>
  {/if}

  <StatusBar />
  <DirtyCloseDialog />
</div>
