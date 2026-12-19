<script lang="ts">
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Badge } from '#lib/components/ui/badge/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import DownloadIcon from '@lucide/svelte/icons/download';
  import EyeIcon from '@lucide/svelte/icons/eye';
  import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
  import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
  import SaveIcon from '@lucide/svelte/icons/save';
  import SearchIcon from '@lucide/svelte/icons/search';
  import SquarePenIcon from '@lucide/svelte/icons/square-pen';
  import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
  import DiffView from './DiffView.svelte';
  import EditorSurface from './EditorSurface.svelte';
  import MarkdownPreview from './MarkdownPreview.svelte';
  import { downloadFile } from '#lib/api.js';
  import { extensionOf, formatSize, isMarkdownPath } from '#lib/fileKind.js';
  import { openEditorFind } from '#lib/state/editorActions.js';
  import { workbench, type FileDocument } from '#lib/state/workbench.svelte.js';

  let { viewId }: { viewId: string } = $props();

  const doc = $derived(workbench.docForView(viewId));
  const isPreviewTab = $derived(!!workbench.tabViews[viewId]?.preview);
  const markdownFile = $derived(!!doc && isMarkdownPath(doc.path));
  let downloadError = $state('');
  let downloading = $state(false);

  function kindLabel(doc: FileDocument): string {
    switch (doc.kind) {
      case 'preview-image':
        return 'image';
      case 'preview-pdf':
        return 'PDF';
      case 'preview-video':
        return 'video';
      case 'preview-audio':
        return 'audio';
      case 'edit':
        return 'text';
      case 'git-diff':
        if (doc.diff?.commit) return `Commit ${doc.diff.commit.slice(0, 7)}`;
        return doc.diff?.staged ? 'Staged' : 'Changes';
      default:
        return doc.oversized ? 'too large' : 'binary';
    }
  }

  async function download(doc: FileDocument) {
    downloading = true;
    downloadError = '';
    try {
      const blob = await downloadFile(doc.path);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = doc.name;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      downloadError = err instanceof Error ? err.message : String(err);
    } finally {
      downloading = false;
    }
  }

  function retry(doc: FileDocument) {
    void workbench.reloadDocument(doc.id);
  }
</script>

{#if doc}
  <div
    class="flex h-full min-h-0 w-full flex-col overflow-hidden bg-background"
    data-view-id={viewId}
  >
    <div
      class="flex h-10 shrink-0 items-center gap-1.5 border-b border-border/70 bg-background px-2 text-xs md:h-8 md:gap-2 md:px-2.5"
    >
      <span
        class="min-w-0 flex-1 truncate font-medium text-foreground"
        title={doc.kind === 'git-diff' ? (doc.diff?.relPath ?? doc.path) : doc.path}
      >
        {doc.kind === 'git-diff' ? (doc.diff?.relPath ?? doc.path) : doc.path}
      </span>
      {#if isPreviewTab}
        <Badge
          variant="secondary"
          class="hidden shrink-0 px-1.5 py-0 text-[10px] font-normal sm:inline-flex"
        >
          Markdown Preview
        </Badge>
      {:else}
        <Badge variant="outline" class="hidden shrink-0 px-1.5 py-0 text-[10px] font-normal sm:inline-flex">
          {kindLabel(doc)}
        </Badge>
      {/if}
      <div class="flex shrink-0 items-center gap-0.5 md:gap-1">
        {#if isPreviewTab}
          {#if doc.dirty}
            <span class="hidden text-[11px] text-muted-foreground sm:inline">Unsaved changes</span>
          {/if}
          <Button
            size="xs"
            variant="secondary"
            class="h-7 px-2 md:h-6"
            aria-label="Open this document in the editor"
            title="Open this document in the editor"
            onclick={() => workbench.openEditorView(viewId)}
          >
            <SquarePenIcon data-icon="inline-start" />
            <span class="hidden md:inline">Edit</span>
          </Button>
        {:else if doc.kind === 'edit' && doc.status === 'ready'}
          {#if doc.dirty && !doc.saving}
            <span class="hidden text-[11px] text-muted-foreground sm:inline">Unsaved</span>
          {/if}
          <Button
            size="xs"
            variant="secondary"
            class="h-7 px-2 md:h-6"
            aria-label="Save"
            title="Save"
            disabled={!doc.dirty || doc.saving}
            onclick={() => void workbench.saveDocument(doc.id)}
          >
            {#if doc.saving}
              <Spinner data-icon="inline-start" />
            {:else}
              <SaveIcon data-icon="inline-start" />
            {/if}
            <span class="hidden md:inline">Save</span>
          </Button>
          {#if markdownFile}
            <Button
              size="xs"
              variant="outline"
              class="h-7 px-2 md:h-6"
              aria-label="Show rendered Markdown preview in a split tab"
              title="Show rendered Markdown preview in a split tab"
              onclick={() => workbench.openMarkdownPreview(viewId)}
            >
              <EyeIcon data-icon="inline-start" />
              <span class="hidden md:inline">Preview</span>
            </Button>
          {/if}
          <Button
            size="icon-xs"
            variant="ghost"
            class="size-7 md:size-6"
            aria-label="Find and replace in file"
            title="Find and replace (Ctrl+F / Ctrl+H)"
            onclick={() => openEditorFind(viewId, true)}
          >
            <SearchIcon />
          </Button>
        {/if}
        {#if doc.kind === 'git-diff'}
          <Button
            size="icon-xs"
            variant="ghost"
            class="size-7 md:size-6"
            aria-label="Refresh diff"
            title="Refresh diff"
            disabled={doc.status === 'loading'}
            onclick={() => void workbench.reloadDocument(doc.id)}
          >
            <RefreshCwIcon />
          </Button>
        {:else if doc.status !== 'loading'}
          <Button
            size="icon-xs"
            variant="ghost"
            class="size-7 md:size-6"
            aria-label="Download {doc.name}"
            title="Download"
            disabled={downloading}
            onclick={() => void download(doc)}
          >
            <DownloadIcon />
          </Button>
        {/if}
      </div>
    </div>

    {#if doc.externalChange}
      <Alert class="rounded-none border-x-0 border-t-0 px-3 py-2">
        <TriangleAlertIcon />
        <AlertTitle>File changed on disk</AlertTitle>
        <AlertDescription>
          <p>
            {doc.name} changed outside the editor while you have unsaved changes. Reload from
            disk to discard your edits, or keep editing (saving will overwrite the on-disk
            version).
          </p>
          {#if doc.externalError}
            <p class="mt-1 break-words text-destructive">{doc.externalError}</p>
          {/if}
          <div class="mt-2 flex flex-wrap gap-2">
            <Button
              size="xs"
              variant="secondary"
              disabled={doc.saving}
              onclick={() => void workbench.reloadExternalChange(doc.id)}
            >
              <RotateCcwIcon data-icon="inline-start" />
              Reload from disk
            </Button>
            <Button
              size="xs"
              variant="outline"
              disabled={doc.saving}
              onclick={() => workbench.keepLocalChanges(doc.id)}
            >
              Keep my changes
            </Button>
          </div>
        </AlertDescription>
      </Alert>
    {/if}
    {#if doc.saveError}
      <Alert variant="destructive" class="rounded-none border-x-0 border-t-0 px-3 py-2">
        <TriangleAlertIcon />
        <AlertTitle>Could not save {doc.name}</AlertTitle>
        <AlertDescription>{doc.saveError}</AlertDescription>
      </Alert>
    {/if}
    {#if downloadError}
      <Alert variant="destructive" class="rounded-none border-x-0 border-t-0 px-3 py-2">
        <TriangleAlertIcon />
        <AlertTitle>Download failed</AlertTitle>
        <AlertDescription>{downloadError}</AlertDescription>
      </Alert>
    {/if}

    <!-- overflow stays visible so Monaco's find/hover tooltips can extend over
         the info bar instead of being clipped at the top of the editor body. -->
    <div class="relative min-h-0 flex-1 overflow-visible">
      {#if doc.status === 'loading'}
        <div class="flex h-full items-center justify-center gap-2 text-sm text-muted-foreground">
          <Spinner />
          Loading {doc.name}…
        </div>
      {:else if doc.status === 'error'}
        <div class="flex h-full items-center justify-center p-6">
          <Alert variant="destructive" class="max-w-lg">
            <TriangleAlertIcon />
            <AlertTitle>Could not load {doc.name}</AlertTitle>
            <AlertDescription>
              <p class="break-words">{doc.error || 'The file could not be read.'}</p>
              <Button size="sm" variant="outline" class="mt-3" onclick={() => retry(doc)}>
                <RotateCcwIcon data-icon="inline-start" />
                Retry
              </Button>
            </AlertDescription>
          </Alert>
        </div>
      {:else if isPreviewTab}
        {#if doc.kind === 'edit' && markdownFile}
          <MarkdownPreview docId={doc.id} />
        {:else}
          <div class="flex h-full flex-col items-center justify-center gap-3 p-6 text-center text-sm text-muted-foreground">
            <p>Preview is only available for Markdown files.</p>
            <Button size="sm" variant="secondary" onclick={() => workbench.openEditorView(viewId)}>
              <SquarePenIcon data-icon="inline-start" />
              Open Editor
            </Button>
          </div>
        {/if}
      {:else if doc.kind === 'git-diff'}
        {#if doc.diff?.binary}
          <div class="flex h-full items-center justify-center p-6 text-center text-sm text-muted-foreground">
            Binary file — no text diff is available.
          </div>
        {:else if doc.diff}
          <DiffView
            {viewId}
            path={doc.diff.relPath}
            original={doc.diff.original}
            modified={doc.diff.modified}
          />
        {/if}
      {:else if doc.kind === 'edit'}
        <EditorSurface {viewId} docId={doc.id} />
      {:else if doc.kind === 'preview-image'}
        <div class="flex h-full items-center justify-center overflow-auto bg-muted/20 p-4">
          {#if doc.previewUrl}
            <img
              src={doc.previewUrl}
              alt={doc.path}
              class="max-h-full max-w-full object-contain shadow-sm"
            />
          {/if}
        </div>
      {:else if doc.kind === 'preview-pdf'}
        <div class="h-full w-full bg-muted/20">
          {#if doc.previewUrl}
            <iframe src={doc.previewUrl} title={doc.path} class="h-full w-full border-0"></iframe>
          {/if}
        </div>
      {:else if doc.kind === 'preview-video'}
        <div class="flex h-full items-center justify-center bg-black/60 p-4">
          {#if doc.previewUrl}
            <!-- svelte-ignore a11y_media_has_caption -->
            <video src={doc.previewUrl} controls preload="metadata" class="max-h-full max-w-full">
              Your browser does not support video playback.
            </video>
          {/if}
        </div>
      {:else if doc.kind === 'preview-audio'}
        <div class="flex h-full items-center justify-center bg-muted/20 p-6">
          {#if doc.previewUrl}
            <!-- svelte-ignore a11y_media_has_caption -->
            <audio src={doc.previewUrl} controls preload="metadata" class="w-full max-w-md">
              Your browser does not support audio playback.
            </audio>
          {/if}
        </div>
      {:else}
        <div class="h-full overflow-auto p-5">
          <div class="mx-auto max-w-xl rounded-lg border border-border/70 bg-card/60 p-5">
            <h3 class="truncate text-sm font-semibold" title={doc.path}>{doc.name}</h3>
            <p class="mt-1 text-xs leading-relaxed text-muted-foreground">
              {#if doc.oversized}
                This file is over 10 MiB, so it is not opened inline. Use Download to save it.
              {:else}
                Binary file — no inline preview is available. Use Download to save it.
              {/if}
            </p>
            <dl class="mt-4 grid grid-cols-[6.5rem_1fr] gap-x-3 gap-y-2 text-xs">
              <dt class="text-muted-foreground">Path</dt>
              <dd class="break-all font-mono text-[11px]">{doc.path}</dd>
              <dt class="text-muted-foreground">Size</dt>
              <dd>{formatSize(doc.size)} ({doc.size} bytes)</dd>
              <dt class="text-muted-foreground">Modified</dt>
              <dd>{doc.modTime ? new Date(doc.modTime).toLocaleString() : '—'}</dd>
              <dt class="text-muted-foreground">Permissions</dt>
              <dd class="font-mono text-[11px]">{doc.permissions || '—'}</dd>
              <dt class="text-muted-foreground">Type</dt>
              <dd>
                {#if extensionOf(doc.path)}
                  .{extensionOf(doc.path)}
                  {doc.oversized ? '' : ' (binary)'}
                {:else}
                  {doc.oversized ? 'no extension' : 'binary (no extension)'}
                {/if}
              </dd>
            </dl>
            <Button size="sm" class="mt-4" onclick={() => void download(doc)} disabled={downloading}>
              {#if downloading}
                <Spinner data-icon="inline-start" />
              {:else}
                <DownloadIcon data-icon="inline-start" />
              {/if}
              Download
            </Button>
          </div>
        </div>
      {/if}
    </div>
  </div>
{/if}
