<script lang="ts">
  import { onMount } from 'svelte';
  import { ApiError, getShellPathSettings, updateShellPathSettings } from '../lib/api';
  import { formatShellPathDirs, parseShellPathDirs } from '../lib/shellPath';

  let { onClose }: { onClose: () => void } = $props();

  let text = $state('');
  let effectivePath = $state('');
  let persistent = $state(false);
  let loading = $state(true);
  let saving = $state(false);
  let error = $state('');
  let saved = $state(false);

  async function load() {
    loading = true;
    error = '';
    try {
      const settings = await getShellPathSettings();
      text = formatShellPathDirs(settings.extra_path_dirs ?? []);
      effectivePath = settings.effective_path ?? '';
      persistent = settings.persistent === true;
    } catch (e) {
      error = e instanceof ApiError ? e.message : 'Failed to load shell PATH settings.';
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void load();
  });

  async function save() {
    saving = true;
    saved = false;
    error = '';
    try {
      const settings = await updateShellPathSettings(parseShellPathDirs(text));
      // Show the server-normalized values (cleaned, ~ expanded, deduped).
      text = formatShellPathDirs(settings.extra_path_dirs ?? []);
      effectivePath = settings.effective_path ?? '';
      persistent = settings.persistent === true;
      saved = true;
    } catch (e) {
      error = e instanceof ApiError ? e.message : 'Failed to save shell PATH settings.';
    } finally {
      saving = false;
    }
  }
</script>

<aside class="drawer" aria-label="Agent shell PATH settings">
  <div class="drawer-header">
    <span class="title">Agent shell PATH</span>
    <span class="header-actions">
      <button type="button" aria-label="Close settings" onclick={onClose}>×</button>
    </span>
  </div>

  <p class="hint">
    Directories prepended to <code>PATH</code> for the agent's shell commands, <code>code_run</code>,
    and new terminals. The agent shell runs non-interactively and does not read <code>.bashrc</code> —
    this is where its <code>PATH</code> comes from. Absolute paths, one per line or comma-separated
    (<code>~</code> expands to the agent's home). Applies to the next command immediately.
  </p>

  {#if loading}
    <p class="empty">Loading…</p>
  {:else}
    <label class="field-label" for="shell-path-dirs">
      Extra PATH directories — one per line or comma-separated
    </label>
    <textarea
      id="shell-path-dirs"
      class="dirs"
      rows="6"
      spellcheck="false"
      aria-describedby="shell-path-format-hint"
      placeholder={'/home/agent/j2v-v0.1.17-linux-x64\n/opt/another-bin'}
      bind:value={text}
      oninput={() => (saved = false)}
    ></textarea>
    <p id="shell-path-format-hint" class="field-hint">
      Enter one directory per line, or comma-separated. Example:
      <code>/home/agent/j2v-v0.1.17-linux-x64, /opt/another-bin</code>
    </p>

    {#if error}
      <p class="error" role="alert">{error}</p>
    {/if}
    {#if saved}
      <p class="saved">Saved.</p>
    {/if}

    <div class="actions">
      <button type="button" class="save" disabled={saving} onclick={() => void save()}>
        {saving ? 'Saving…' : 'Save'}
      </button>
      <span class="persist-note">
        {persistent ? 'Persisted across restarts.' : 'Session only — not persisted.'}
      </span>
    </div>

    {#if effectivePath}
      <div class="effective">
        <span class="effective-label">Effective PATH</span>
        <code class="effective-value">{effectivePath}</code>
      </div>
    {/if}
  {/if}
</aside>

<style>
  .drawer {
    position: fixed;
    top: 37px;
    right: 0;
    bottom: 0;
    width: 420px;
    max-width: 94vw;
    z-index: 40;
    display: flex;
    flex-direction: column;
    background: #141414;
    border-left: 1px solid #333;
    box-shadow: -8px 0 24px rgba(0, 0, 0, 0.45);
    padding: 0.7rem 0.9rem;
    overflow-y: auto;
  }
  .drawer-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-bottom: 0.5rem;
  }
  .title {
    font-weight: 700;
  }
  .header-actions {
    display: flex;
    gap: 0.4rem;
  }
  .hint {
    color: #bdbdbd;
    font-size: 0.78rem;
    line-height: 1.45;
    margin: 0 0 0.8rem;
  }
  .hint code {
    color: #e6e6e6;
  }
  .field-label {
    font-size: 0.78rem;
    font-weight: 600;
    color: #d6d6d6;
    margin-bottom: 0.3rem;
  }
  .dirs {
    width: 100%;
    box-sizing: border-box;
    background: #1b1b1b;
    border: 1px solid #333;
    border-radius: 4px;
    color: #e6e6e6;
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.8rem;
    line-height: 1.45;
    padding: 0.45rem 0.55rem;
    resize: vertical;
  }
  .field-hint {
    color: #8a8a8a;
    font-size: 0.75rem;
    line-height: 1.45;
    margin: 0.35rem 0 0;
  }
  .field-hint code {
    color: #c9c9c9;
    word-break: break-all;
  }
  .error {
    color: #ff9a9a;
    font-size: 0.78rem;
    margin: 0.5rem 0 0;
  }
  .saved {
    color: #7ee2a0;
    font-size: 0.78rem;
    margin: 0.5rem 0 0;
  }
  .actions {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    margin-top: 0.7rem;
  }
  .save {
    background: #1e3a5f;
    color: #e6f0ff;
    border: 1px solid #2c5a94;
    border-radius: 4px;
    padding: 0.35rem 0.9rem;
    font-size: 0.8rem;
    font-weight: 600;
    cursor: pointer;
  }
  .save:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .persist-note {
    color: #8a8a8a;
    font-size: 0.75rem;
  }
  .empty {
    color: #9a9a9a;
    font-size: 0.85rem;
  }
  .effective {
    margin-top: 1rem;
    border-top: 1px solid #262626;
    padding-top: 0.6rem;
  }
  .effective-label {
    display: block;
    font-size: 0.72rem;
    font-weight: 600;
    color: #8a8a8a;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    margin-bottom: 0.3rem;
  }
  .effective-value {
    color: #bdbdbd;
    font-size: 0.72rem;
    line-height: 1.45;
    word-break: break-all;
    white-space: pre-wrap;
  }
</style>
