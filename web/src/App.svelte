<script lang="ts">
  import AuthGate from './components/AuthGate.svelte';
  import ActivityPanel from './components/ActivityPanel.svelte';
  import ShellPathPanel from './components/ShellPathPanel.svelte';
  import FileManager from './components/FileManager.svelte';
  import FileEditor from './components/FileEditor.svelte';
  import TerminalTabs from './components/TerminalTabs.svelte';
  import { logout } from './lib/api';
  import { isPathUnderDir, retargetPathOnRename } from './lib/fileKind';

  let selectedPath = $state<string | null>(null);
  // Bumped on every FileManager selection (and terminal link click) so
  // FileEditor reopens/reactivates the file even when selectedPath's
  // string is unchanged (tab closed/backgrounded, same file re-clicked).
  let openRequest = $state<{ path: string; nonce: number } | null>(null);
  let openNonce = 0;
  // FileManager rename/delete sync requests for FileEditor (retarget /
  // close affected tabs), also nonce-driven.
  let renameRequest = $state<{ from: string; to: string; nonce: number } | null>(null);
  let renameNonce = 0;
  let deleteRequest = $state<{ path: string; isDir: boolean; nonce: number } | null>(null);
  let deleteNonce = 0;
  let terminalHeight = $state(320);
  let dragging = $state(false);
  // Monitor drawer (MCP activity feed). The panel polls only while mounted,
  // so closing it stops all activity traffic.
  let monitorOpen = $state(false);
  // Agent shell PATH settings drawer (extra PATH dirs for the agent shell).
  // Mutually exclusive with the monitor: both are right-side drawers.
  let settingsOpen = $state(false);
  // Reveal request from a terminal file-path click: the nonce makes
  // re-clicking the same file re-trigger the line jump in FileEditor.
  let revealRequest = $state<{ path: string; line?: number; nonce: number } | null>(null);
  let revealNonce = 0;

  function bumpOpenRequest(p: string) {
    openNonce += 1;
    openRequest = { path: p, nonce: openNonce };
  }

  function onSelect(path: string | null) {
    selectedPath = path;
    if (path) bumpOpenRequest(path);
  }

  // FileEditor reports its active tab (switch/close/open) so the
  // FileManager highlight follows the editor; clearing when no tab remains.
  function onActivePathChange(path: string | null) {
    if (selectedPath !== path) selectedPath = path;
  }

  function onFileRenamed(from: string, to: string) {
    renameNonce += 1;
    renameRequest = { from, to, nonce: renameNonce };
    if (selectedPath) {
      const retargeted = retargetPathOnRename(selectedPath, from, to);
      if (retargeted) selectedPath = retargeted;
    }
  }

  function onFileDeleted(path: string, isDir: boolean) {
    deleteNonce += 1;
    deleteRequest = { path, isDir, nonce: deleteNonce };
    if (selectedPath) {
      const gone = selectedPath === path || (isDir && isPathUnderDir(selectedPath, path));
      if (gone) selectedPath = null;
    }
  }

  function onOpenFile(path: string, line?: number) {
    selectedPath = path;
    bumpOpenRequest(path);
    revealNonce += 1;
    revealRequest = { path, line, nonce: revealNonce };
  }

  async function signOut() {
    try {
      await logout();
    } catch {
      // Reload regardless: the gate will re-check status.
    }
    window.location.reload();
  }

  function startTerminalResize(event: PointerEvent) {
    event.preventDefault();
    dragging = true;
    const startY = event.clientY;
    const startHeight = terminalHeight;
    const onMove = (moveEvent: PointerEvent) => {
      // Dragging the divider up grows the terminal pane.
      const next = startHeight + (startY - moveEvent.clientY);
      terminalHeight = Math.max(140, Math.min(next, window.innerHeight - 220));
    };
    const onUp = () => {
      dragging = false;
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
  }
</script>

<AuthGate>
  <div class="shell">
    <header class="topbar">
      <span class="brand">sandboxd</span>
      <span class="top-actions">
        <button
          type="button"
          aria-pressed={monitorOpen}
          onclick={() => {
            monitorOpen = !monitorOpen;
            if (monitorOpen) settingsOpen = false;
          }}
        >
          Monitor
        </button>
        <button
          type="button"
          aria-pressed={settingsOpen}
          onclick={() => {
            settingsOpen = !settingsOpen;
            if (settingsOpen) monitorOpen = false;
          }}
        >
          Settings
        </button>
        <button type="button" onclick={() => void signOut()}>Sign out</button>
      </span>
    </header>
    {#if monitorOpen}
      <ActivityPanel onClose={() => (monitorOpen = false)} />
    {/if}
    {#if settingsOpen}
      <ShellPathPanel onClose={() => (settingsOpen = false)} />
    {/if}
    <div class="main">
      <aside class="left">
        <FileManager {selectedPath} {onSelect} {onFileRenamed} {onFileDeleted} />
      </aside>
      <section class="right">
        <div class="editor-pane">
          <FileEditor
            path={selectedPath}
            {openRequest}
            {revealRequest}
            {onActivePathChange}
            {renameRequest}
            {deleteRequest}
          />
        </div>
        <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
        <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
        <div
          class="splitter"
          class:dragging
          role="separator"
          aria-orientation="horizontal"
          aria-label="Resize terminal pane"
          tabindex="0"
          onpointerdown={startTerminalResize}
          onkeydown={(e) => {
            if (e.key === 'ArrowUp') terminalHeight = Math.min(terminalHeight + 16, window.innerHeight - 220);
            if (e.key === 'ArrowDown') terminalHeight = Math.max(140, terminalHeight - 16);
          }}
        ></div>
        <div class="terminal-pane" style="height: {terminalHeight}px">
          <TerminalTabs {onOpenFile} />
        </div>
      </section>
    </div>
  </div>
</AuthGate>

<style>
  .shell {
    display: flex;
    flex-direction: column;
    height: 100%;
  }
  .topbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.4rem 0.7rem;
    border-bottom: 1px solid #333;
    background: #1b1b1b;
  }
  .brand {
    font-weight: 700;
  }
  .top-actions {
    display: flex;
    gap: 0.4rem;
    margin-left: auto;
  }
  .main {
    display: flex;
    flex: 1;
    min-height: 0;
  }
  .left {
    width: 330px;
    flex: none;
    border-right: 1px solid #333;
    min-height: 0;
    background: #1a1a1a;
  }
  .right {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
    min-height: 0;
  }
  .editor-pane {
    flex: 1;
    min-height: 120px;
  }
  .splitter {
    height: 7px;
    flex: none;
    cursor: row-resize;
    background: #2b2b2b;
    border-top: 1px solid #3d3d3d;
    border-bottom: 1px solid #3d3d3d;
    touch-action: none;
  }
  .splitter:hover,
  .splitter.dragging {
    background: #4a6fa5;
  }
  .terminal-pane {
    flex: none;
    min-height: 140px;
  }
</style>
