<script lang="ts">
  import { untrack } from 'svelte';
  import { downloadFile, readFile, writeFile } from '../lib/api';

  let { path = null }: { path?: string | null } = $props();

  let content = $state('');
  let original = $state('');
  let binary = $state(false);
  let loading = $state(false);
  let saving = $state(false);
  let error = $state('');
  let previewUrl = $state<string | null>(null);

  const dirty = $derived(binary ? false : content !== original);

  const lowerPath = $derived((path ?? '').toLowerCase());
  const isImage = $derived(
    /\.(png|jpe?g|gif|webp|svg|bmp|avif)$/.test(lowerPath),
  );
  const isPdf = $derived(lowerPath.endsWith('.pdf'));

  function clearPreview() {
    // Untracked: this runs inside the load $effect below, and reading
    // previewUrl there would make the effect depend on (and re-run for)
    // its own preview assignments.
    untrack(() => {
      if (previewUrl) {
        URL.revokeObjectURL(previewUrl);
        previewUrl = null;
      }
    });
  }

  $effect(() => {
    const requested = path;
    clearPreview();
    content = '';
    original = '';
    binary = false;
    error = '';

    if (!requested) {
      loading = false;
      return;
    }

    loading = true;
    void (async () => {
      try {
        const data = await readFile(requested);
        if (path !== requested) return; // stale load
        binary = data.binary;
        if (!data.binary) {
          content = data.content;
          original = data.content;
        } else {
          // Binary content is not inlined by the API; fetch the raw bytes
          // (cookie-authed) for image/PDF preview and download.
          const blob = await downloadFile(requested);
          if (path !== requested) return;
          previewUrl = URL.createObjectURL(blob);
        }
      } catch (err) {
        if (path === requested) {
          error = err instanceof Error ? err.message : String(err);
        }
      } finally {
        if (path === requested) loading = false;
      }
    })();

    return () => clearPreview();
  });

  async function save() {
    if (!path || binary || saving) return;
    saving = true;
    error = '';
    try {
      await writeFile(path, content);
      original = content;
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    } finally {
      saving = false;
    }
  }

  async function download() {
    if (!path) return;
    try {
      const blob = previewUrl ? await (await fetch(previewUrl)).blob() : await downloadFile(path);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = path.split(/[\\/]/).pop() ?? 'download';
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
    }
  }

  function onKeydown(event: KeyboardEvent) {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
      event.preventDefault();
      void save();
    }
  }
</script>

<div class="editor">
  <div class="bar">
    <span class="path" title={path ?? ''}>
      {#if path}
        {path}{#if dirty}<span class="dirty" title="Unsaved changes"> ●</span>{/if}
      {:else}
        <span class="muted">No file selected</span>
      {/if}
    </span>
    {#if path}
      {#if !binary}
        <button type="button" onclick={() => void save()} disabled={!dirty || saving}>
          {saving ? 'Saving…' : 'Save'}
        </button>
      {/if}
      <button type="button" onclick={() => void download()}>Download</button>
    {/if}
  </div>
  {#if error}
    <p class="error" role="alert">{error}</p>
  {/if}
  {#if !path}
    <p class="muted pad">Select a file in the file manager to view or edit it.</p>
  {:else if loading}
    <p class="muted pad">Loading…</p>
  {:else if binary}
    <div class="preview">
      {#if isImage && previewUrl}
        <img src={previewUrl} alt={path} />
      {:else if isPdf && previewUrl}
        <!-- PDF preview via the browser's built-in viewer. -->
        <iframe src={previewUrl} title={path}></iframe>
      {:else}
        <p class="muted">Binary file — preview not available. Use Download to save it.</p>
      {/if}
    </div>
  {:else}
    <textarea
      class="text"
      spellcheck="false"
      bind:value={content}
      onkeydown={onKeydown}
      aria-label="File content"
    ></textarea>
  {/if}
</div>

<style>
  .editor {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
  }
  .bar {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    padding: 0.45rem 0.5rem;
    border-bottom: 1px solid #333;
  }
  .path {
    margin-right: auto;
    font-size: 0.85rem;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .dirty {
    color: #fab005;
  }
  .bar button {
    font-size: 0.78rem;
    padding: 0.25rem 0.5rem;
  }
  .error {
    color: #ff8787;
    margin: 0;
    padding: 0.4rem 0.55rem;
    font-size: 0.82rem;
  }
  .muted {
    color: #9a9a9a;
  }
  .pad {
    padding: 0.6rem;
  }
  .text {
    flex: 1;
    min-height: 0;
    resize: none;
    border: none;
    outline: none;
    padding: 0.6rem;
    background: transparent;
    color: inherit;
    font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
    font-size: 0.88rem;
    line-height: 1.45;
    tab-size: 4;
  }
  .preview {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding: 0.6rem;
  }
  .preview img {
    max-width: 100%;
    height: auto;
  }
  .preview iframe {
    width: 100%;
    height: 100%;
    min-height: 300px;
    border: 1px solid #333;
    background: #fff;
  }
</style>
