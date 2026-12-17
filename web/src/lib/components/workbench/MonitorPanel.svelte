<script lang="ts">
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Badge } from '#lib/components/ui/badge/index.js';
  import { Button } from '#lib/components/ui/button/index.js';
  import * as Empty from '#lib/components/ui/empty/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import ActivityIcon from '@lucide/svelte/icons/activity';
  import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
  import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
  import Trash2Icon from '@lucide/svelte/icons/trash-2';
  import { clearActivity, getActivity } from '#lib/api.js';
  import {
    activityStats,
    applyActivityEvents,
    formatActivityTime,
    formatDuration,
    type ActivityRow,
  } from '#lib/activity.js';

  let { active }: { active: boolean } = $props();

  const POLL_MS = 2000;
  let rows = $state<ActivityRow[]>([]);
  let latestSeq = $state(0);
  let expanded = $state<Record<string, boolean>>({});
  let loading = $state(false);
  let loadError = $state('');
  let hasLoaded = $state(false);
  let alive = true;

  const stats = $derived(activityStats(rows));
  const topToolsText = $derived(
    stats.topTools
      .slice(0, 3)
      .map((t) => `${t.tool} ×${t.count}`)
      .join(' · '),
  );

  async function poll() {
    if (!alive) return;
    try {
      const resp = hasLoaded
        ? await getActivity(latestSeq, 200)
        : await getActivity(0, 500);
      if (!alive) return;
      rows = applyActivityEvents(rows, resp.events ?? []);
      if (typeof resp.latest_seq === 'number') latestSeq = resp.latest_seq;
      hasLoaded = true;
      loadError = '';
    } catch (err) {
      if (!alive) return;
      if (!hasLoaded) {
        loadError = err instanceof Error ? err.message : 'Failed to load activity.';
      }
    } finally {
      loading = false;
    }
  }

  // Poll only while this sidebar tab is visible and the sidebar is expanded.
  $effect(() => {
    if (!active) return;
    loading = !hasLoaded;
    void poll();
    const timer = setInterval(() => void poll(), POLL_MS);
    return () => clearInterval(timer);
  });

  $effect(() => {
    return () => {
      alive = false;
    };
  });

  function toggle(id: string) {
    expanded = { ...expanded, [id]: !expanded[id] };
  }

  function detailText(row: ActivityRow): string {
    const lines: string[] = [];
    if (row.args_summary) lines.push(`Args: ${row.args_summary}`);
    if (row.result_summary) lines.push(`Result: ${row.result_summary}`);
    if (row.error) lines.push(`Error: ${row.error}`);
    return lines.join('\n') || 'No details.';
  }

  async function clear() {
    try {
      await clearActivity();
      rows = [];
      expanded = {};
      latestSeq = 0;
      hasLoaded = false;
    } catch {
      // Keep the local list when the clear request fails.
    }
  }

  function statusVariant(status: string): 'default' | 'secondary' | 'destructive' | 'outline' {
    if (status === 'succeeded') return 'secondary';
    if (status === 'failed') return 'destructive';
    if (status === 'running') return 'default';
    return 'outline';
  }
</script>

<div class="flex h-full min-h-0 flex-col">
  <div class="flex shrink-0 items-center justify-between gap-2 border-b border-border/70 px-3 py-2">
    <div class="min-w-0">
      <div class="flex items-center gap-1.5 text-xs font-medium">
        <ActivityIcon class="size-3.5 text-primary" />
        Agent activity
      </div>
      <p class="mt-0.5 text-[11px] text-muted-foreground">
        MCP tool calls · {stats.total} total · {stats.running} running · {stats.failed} failed
      </p>
    </div>
    <Button
      size="xs"
      variant="ghost"
      class="shrink-0 text-muted-foreground hover:text-foreground"
      disabled={rows.length === 0}
      onclick={() => void clear()}
      title="Clear activity feed"
    >
      <Trash2Icon data-icon="inline-start" />
      Clear
    </Button>
  </div>

  {#if topToolsText}
    <div class="shrink-0 truncate border-b border-border/50 px-3 py-1.5 text-[11px] text-muted-foreground">
      {topToolsText}
    </div>
  {/if}

  <div class="min-h-0 flex-1 overflow-y-auto">
    {#if loading && !hasLoaded}
      <div class="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground">
        <Spinner />
        Loading activity…
      </div>
    {:else if loadError && !hasLoaded}
      <div class="p-3">
        <Alert variant="destructive">
          <AlertTitle>Monitor unavailable</AlertTitle>
          <AlertDescription>{loadError}</AlertDescription>
        </Alert>
      </div>
    {:else if rows.length === 0}
      <Empty.Root class="h-full p-4">
        <Empty.Header>
          <Empty.Media variant="icon">
            <ActivityIcon />
          </Empty.Media>
          <Empty.Title>No agent activity yet</Empty.Title>
          <Empty.Description>
            MCP client connections and tool calls appear here while the Monitor tab is open.
          </Empty.Description>
        </Empty.Header>
      </Empty.Root>
    {:else}
      <ul class="divide-y divide-border/50">
        {#each rows as row (row.id)}
          <li>
            {#if row.kind === 'client'}
              <div class="flex items-start gap-2 px-3 py-2 text-[11px] text-muted-foreground">
                <span class="w-14 shrink-0 tabular-nums">{formatActivityTime(row.time)}</span>
                <span class="break-all">Client connected — {row.client || row.args_summary}</span>
              </div>
            {:else}
              <button
                type="button"
                class="flex w-full items-start gap-2 px-3 py-2 text-left text-xs transition-colors hover:bg-muted/40 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
                aria-expanded={!!expanded[row.id]}
                onclick={() => toggle(row.id)}
              >
                <span class="w-14 shrink-0 pt-0.5 text-[11px] tabular-nums text-muted-foreground">
                  {formatActivityTime(row.time)}
                </span>
                <span class="min-w-0 flex-1">
                  <span class="flex flex-wrap items-center gap-1.5">
                    <Badge variant={statusVariant(row.status)} class="px-1.5 py-0 text-[10px] font-medium">
                      {row.status || 'event'}
                    </Badge>
                    <span class="break-all font-medium">{row.tool || 'tool call'}</span>
                  </span>
                  {#if row.client}
                    <span class="mt-0.5 block truncate text-[11px] text-muted-foreground">
                      {row.client}
                    </span>
                  {/if}
                </span>
                <span class="flex shrink-0 items-center gap-1 pt-0.5 text-[11px] text-muted-foreground">
                  {#if row.status !== 'running'}
                    <span class="tabular-nums">{formatDuration(row.duration_ms)}</span>
                  {/if}
                  {#if expanded[row.id]}
                    <ChevronDownIcon class="size-3.5" />
                  {:else}
                    <ChevronRightIcon class="size-3.5" />
                  {/if}
                </span>
              </button>
              {#if expanded[row.id]}
                <pre
                  class="border-t border-border/40 bg-muted/20 px-3 py-2 text-[11px] leading-relaxed whitespace-pre-wrap break-words text-muted-foreground">{detailText(row)}</pre>
              {/if}
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </div>
</div>
