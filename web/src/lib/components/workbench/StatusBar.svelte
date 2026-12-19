<script lang="ts">
  import PanelLeftIcon from '@lucide/svelte/icons/panel-left';
  import SquareTerminalIcon from '@lucide/svelte/icons/square-terminal';
  import { ui } from '#lib/state/ui.svelte.js';
  import { terminals } from '#lib/state/terminals.svelte.js';
  import { isMobile } from '#lib/state/viewport.svelte.js';
  import { workbench } from '#lib/state/workbench.svelte.js';
  import AccountMenu from './AccountMenu.svelte';

  const activeDoc = $derived(
    workbench.focusedViewId ? workbench.docForView(workbench.focusedViewId) : null,
  );
  const running = $derived(terminals.sessions.filter((s) => s.status === 'running').length);
  const total = $derived(terminals.sessions.length);
</script>

<footer
  class="flex h-7 shrink-0 items-center gap-3 overflow-hidden border-t border-border/70 bg-card/80 px-2.5 text-[11px] text-muted-foreground md:h-6"
>
  {#if !isMobile.current}
    {#if ui.sidebarCollapsed}
      <button
        type="button"
        class="flex size-6 shrink-0 items-center justify-center rounded hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
        aria-label="Show sidebar"
        title="Show sidebar (Ctrl+B)"
        onclick={() => ui.toggleSidebar()}
      >
        <PanelLeftIcon class="size-3.5" />
      </button>
    {/if}
    <AccountMenu triggerClass="size-6 shrink-0 rounded" />
  {/if}

  <span class="min-w-0 flex-1 truncate" title={activeDoc?.path ?? ''}>
    {#if activeDoc}
      {activeDoc.path}{#if activeDoc.dirty}<span class="text-foreground"> · unsaved</span>{/if}
    {:else}
      No file open
    {/if}
  </span>

  <button
    type="button"
    class="flex h-6 shrink-0 items-center gap-1 rounded px-1.5 hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
    title="Toggle terminal panel"
    onclick={() => ui.setTerminalPanelOpen(!ui.terminalPanelOpen)}
  >
    <SquareTerminalIcon class="size-3" />
    {running}/{total}
  </button>

  <span class="hidden shrink-0 sm:inline">sandboxd</span>
</footer>
