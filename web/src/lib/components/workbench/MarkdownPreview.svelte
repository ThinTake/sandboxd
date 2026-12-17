<script lang="ts">
  import DOMPurify from 'dompurify';
  import { marked } from 'marked';
  import { workbench } from '#lib/state/workbench.svelte.js';

  let { docId }: { docId: string } = $props();

  // Read the live Monaco model so previews follow unsaved edits. `revision`
  // is bumped by the store on every model change, making this derived value
  // recompute even when the dirty boolean does not change.
  const source = $derived.by(() => {
    const doc = workbench.docs[docId];
    if (!doc) return '';
    void doc.revision;
    return workbench.getModel(docId)?.getValue() ?? doc.original;
  });

  const html = $derived.by(() => {
    if (!source.trim()) {
      return '<p class="text-muted-foreground">Nothing to preview yet.</p>';
    }
    const rendered = marked.parse(source, { async: false, gfm: true, breaks: false }) as string;
    // Markdown may come from untrusted files: always sanitize before injecting.
    const clean = DOMPurify.sanitize(rendered);
    return clean.replace(/<a\s/gi, '<a target="_blank" rel="noopener noreferrer" ');
  });
</script>

<div class="h-full overflow-auto bg-background">
  <article class="markdown-body mx-auto max-w-3xl px-5 py-4 sm:px-8 sm:py-6">
    {@html html}
  </article>
</div>

<style>
  .markdown-body {
    color: var(--foreground);
    font-size: 0.875rem;
    line-height: 1.65;
    overflow-wrap: anywhere;
  }

  .markdown-body :global(> :first-child) {
    margin-top: 0;
  }

  .markdown-body :global(> :last-child) {
    margin-bottom: 0;
  }

  .markdown-body :global(h1),
  .markdown-body :global(h2),
  .markdown-body :global(h3),
  .markdown-body :global(h4),
  .markdown-body :global(h5),
  .markdown-body :global(h6) {
    color: var(--foreground);
    font-weight: 600;
    line-height: 1.3;
    margin: 1.5em 0 0.6em;
  }

  .markdown-body :global(h1) {
    font-size: 1.5rem;
    padding-bottom: 0.35rem;
    border-bottom: 1px solid var(--border);
  }

  .markdown-body :global(h2) {
    font-size: 1.2rem;
    padding-bottom: 0.25rem;
    border-bottom: 1px solid color-mix(in oklch, var(--border) 70%, transparent);
  }

  .markdown-body :global(h3) {
    font-size: 1.05rem;
  }

  .markdown-body :global(h4) {
    font-size: 0.95rem;
  }

  .markdown-body :global(p),
  .markdown-body :global(ul),
  .markdown-body :global(ol),
  .markdown-body :global(blockquote),
  .markdown-body :global(pre),
  .markdown-body :global(table) {
    margin: 0.85em 0;
  }

  .markdown-body :global(ul) {
    list-style: disc;
    padding-left: 1.4rem;
  }

  .markdown-body :global(ol) {
    list-style: decimal;
    padding-left: 1.5rem;
  }

  .markdown-body :global(li) {
    margin: 0.25em 0;
  }

  .markdown-body :global(li > p) {
    margin: 0.3em 0;
  }

  .markdown-body :global(a) {
    color: var(--primary);
    text-decoration: underline;
    text-underline-offset: 2px;
  }

  .markdown-body :global(a:hover) {
    color: color-mix(in oklch, var(--primary) 82%, white);
  }

  .markdown-body :global(code) {
    font-family: var(--font-mono);
    font-size: 0.82em;
    padding: 0.12em 0.35em;
    border-radius: 4px;
    background: var(--muted);
    color: var(--foreground);
  }

  .markdown-body :global(pre) {
    overflow-x: auto;
    padding: 0.8rem 1rem;
    border: 1px solid var(--border);
    border-radius: 8px;
    background: color-mix(in oklch, var(--muted) 55%, transparent);
    line-height: 1.55;
  }

  .markdown-body :global(pre code) {
    padding: 0;
    border-radius: 0;
    background: transparent;
    font-size: 0.8rem;
  }

  .markdown-body :global(blockquote) {
    padding-left: 0.85rem;
    border-left: 2px solid color-mix(in oklch, var(--primary) 65%, transparent);
    color: var(--muted-foreground);
  }

  .markdown-body :global(hr) {
    margin: 1.25rem 0;
    border: 0;
    border-top: 1px solid var(--border);
  }

  .markdown-body :global(table) {
    display: block;
    width: max-content;
    max-width: 100%;
    overflow-x: auto;
    border-collapse: collapse;
    font-size: 0.82rem;
  }

  .markdown-body :global(th),
  .markdown-body :global(td) {
    padding: 0.4rem 0.65rem;
    border: 1px solid var(--border);
    text-align: left;
    vertical-align: top;
  }

  .markdown-body :global(th) {
    background: color-mix(in oklch, var(--muted) 55%, transparent);
    font-weight: 600;
  }

  .markdown-body :global(img) {
    max-width: 100%;
    height: auto;
    border-radius: 6px;
  }

  .markdown-body :global(input[type='checkbox']) {
    margin-right: 0.4rem;
    vertical-align: middle;
  }
</style>
