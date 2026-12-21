<script lang="ts">
  import * as AlertDialog from '#lib/components/ui/alert-dialog/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Empty from '#lib/components/ui/empty/index.js';
  import { Input } from '#lib/components/ui/input/index.js';
  import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
  import FingerprintIcon from '@lucide/svelte/icons/fingerprint';
  import PlusIcon from '@lucide/svelte/icons/plus';
  import SquareTerminalIcon from '@lucide/svelte/icons/square-terminal';
  import XIcon from '@lucide/svelte/icons/x';
  import TerminalHost from './TerminalHost.svelte';
  import { ui } from '#lib/state/ui.svelte.js';
  import { sudoPasskey } from '#lib/state/sudoPasskey.svelte.js';
  import { terminals, type TerminalSession } from '#lib/state/terminals.svelte.js';

  let renamingId = $state<string | null>(null);
  let renameValue = $state('');
  let killTarget = $state<TerminalSession | null>(null);
  let suppressBlurCommit = false;

  $effect(() => {
    terminals.setPanelVisible(ui.terminalPanelOpen);
  });

  function startRename(session: TerminalSession) {
    suppressBlurCommit = false;
    renamingId = session.id;
    renameValue = session.title;
  }

  function cancelRename() {
    suppressBlurCommit = true;
    renamingId = null;
  }

  async function commitRename(session: TerminalSession) {
    if (suppressBlurCommit) {
      suppressBlurCommit = false;
      return;
    }
    if (renamingId !== session.id) return;
    renamingId = null;
    const value = renameValue.trim();
    if (!value || value === session.title) return;
    await terminals.rename(session.id, value);
  }

  function requestClose(session: TerminalSession) {
    if (session.status === 'running') {
      killTarget = session;
    } else {
      void terminals.kill(session.id);
    }
  }

  async function confirmKill() {
    const target = killTarget;
    killTarget = null;
    if (target) await terminals.kill(target.id);
  }

  async function createTerminal() {
    ui.setTerminalPanelOpen(true);
    await terminals.create();
  }
</script>

<div class="flex h-full min-h-0 flex-col overflow-hidden border-t border-border/70 bg-[#111111]">
  <div
    class="flex h-10 shrink-0 items-center gap-1 border-b border-border/70 bg-card/70 px-1.5 md:h-9"
  >
    <div
      class="hidden shrink-0 items-center gap-1.5 px-1.5 text-[11px] font-medium uppercase tracking-wider text-muted-foreground sm:flex"
    >
      <SquareTerminalIcon class="size-3.5" />
      Terminal
    </div>

    <div
      role="tablist"
      aria-label="Terminal sessions"
      class="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto py-1 [scrollbar-width:none]"
    >
      {#each terminals.sessions as session (session.id)}
        {@const active = terminals.activeId === session.id}
        <div
          class="group flex h-8 max-w-56 shrink-0 items-center rounded-md border text-xs transition-colors md:h-7 {active
            ? 'border-border bg-background text-foreground shadow-sm'
            : 'border-transparent text-muted-foreground hover:bg-muted/60 hover:text-foreground'}"
        >
          {#if renamingId === session.id}
            <Input
              class="h-6 w-32 rounded-sm px-1.5 py-0 text-xs"
              aria-label="Rename terminal {session.title}"
              bind:value={renameValue}
              autofocus
              onkeydown={(event) => {
                if (event.key === 'Enter') void commitRename(session);
                if (event.key === 'Escape') cancelRename();
              }}
              onblur={() => void commitRename(session)}
            />
          {:else}
            <button
              type="button"
              role="tab"
              aria-selected={active}
              class="flex h-full min-w-0 items-center gap-1.5 rounded-l-md px-2 text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
              title="{session.title} — {session.cwd} (double-click to rename)"
              onclick={() => terminals.setActive(session.id)}
              ondblclick={() => startRename(session)}
            >
              {#if session.status === 'running'}
                <span
                  class="size-1.5 shrink-0 rounded-full {session.connected
                    ? 'bg-primary'
                    : 'bg-muted-foreground'}"
                  aria-hidden="true"
                ></span>
                <span class="sr-only">{session.connected ? 'running' : 'reconnecting'}</span>
              {:else}
                <span class="shrink-0 text-[10px] tabular-nums text-muted-foreground">
                  exit {session.exit_code ?? 0}
                </span>
              {/if}
              <span class="truncate">{session.title}</span>
            </button>
          {/if}
          <button
            type="button"
            class="mr-1 flex size-7 shrink-0 items-center justify-center rounded-sm text-muted-foreground opacity-70 hover:bg-muted hover:text-foreground hover:opacity-100 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring md:size-5"
            aria-label="Close terminal {session.title}"
            title={session.status === 'running' ? 'Kill and close terminal' : 'Close terminal tab'}
            onclick={() => requestClose(session)}
          >
            <XIcon class="size-3.5" />
          </button>
        </div>
      {/each}
    </div>

    <div class="flex shrink-0 items-center gap-0.5">
      <Button
        size="icon-xs"
        variant="ghost"
        class="size-8 md:size-6"
        aria-label="New terminal"
        title="New terminal"
        onclick={() => void createTerminal()}
      >
        <PlusIcon />
      </Button>
      <Button
        size="icon-xs"
        variant="ghost"
        class="size-8 md:size-6"
        aria-label="Collapse terminal panel"
        title="Collapse terminal panel (Ctrl+`)"
        onclick={() => ui.setTerminalPanelOpen(false)}
      >
        <ChevronDownIcon />
      </Button>
    </div>
  </div>

  <div class="relative min-h-0 flex-1">
    {#each terminals.sessions as session (session.id)}
      <div
        class="absolute inset-0 px-2 pb-1 pt-1.5 {terminals.activeId === session.id
          ? ''
          : 'invisible pointer-events-none'}"
        aria-hidden={terminals.activeId !== session.id}
      >
        <TerminalHost sessionId={session.id} />
        {#if terminals.activeId === session.id && session.sudoPrompt && sudoPasskey.configured}
          <div class="pointer-events-none absolute inset-x-0 bottom-3 z-10 flex justify-end px-4">
            <Button
              size="sm"
              class="pointer-events-auto shadow-lg"
              disabled={terminals.sudoFillingId !== null}
              onclick={() => void terminals.fillSudoPassword(session.id)}
            >
              <FingerprintIcon data-icon="inline-start" />
              {terminals.sudoFillingId === session.id ? 'Waiting for passkey…' : 'Fill sudo password'}
            </Button>
          </div>
        {/if}
      </div>
    {/each}

    {#if terminals.sessions.length === 0}
      <div class="absolute inset-0 flex items-center justify-center p-4">
        <Empty.Root class="max-w-sm p-4">
          <Empty.Header>
            <Empty.Media variant="icon">
              <SquareTerminalIcon />
            </Empty.Media>
            <Empty.Title>No terminals yet</Empty.Title>
            <Empty.Description>
              Start a shell in the workspace. Terminals keep running when you switch tabs or
              collapse this panel.
            </Empty.Description>
          </Empty.Header>
          <Empty.Content>
            <Button size="sm" onclick={() => void createTerminal()}>
              <PlusIcon data-icon="inline-start" />
              New Terminal
            </Button>
          </Empty.Content>
        </Empty.Root>
      </div>
    {/if}
  </div>
</div>

<AlertDialog.Root open={killTarget !== null} onOpenChange={(open) => !open && (killTarget = null)}>
  <AlertDialog.Content>
    <AlertDialog.Header>
      <AlertDialog.Title>Kill terminal “{killTarget?.title}”?</AlertDialog.Title>
      <AlertDialog.Description>
        This closes the shell and stops anything running in it. Scrollback for this terminal
        is discarded.
      </AlertDialog.Description>
    </AlertDialog.Header>
    <AlertDialog.Footer>
      <AlertDialog.Cancel>Cancel</AlertDialog.Cancel>
      <AlertDialog.Action onclick={() => void confirmKill()}>Kill Terminal</AlertDialog.Action>
    </AlertDialog.Footer>
  </AlertDialog.Content>
</AlertDialog.Root>
