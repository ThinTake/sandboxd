<script lang="ts">
  import { Alert, AlertDescription, AlertTitle } from '#lib/components/ui/alert/index.js';
  import { Badge } from '#lib/components/ui/badge/index.js';
  import * as Empty from '#lib/components/ui/empty/index.js';
  import { Spinner } from '#lib/components/ui/spinner/index.js';
  import CpuIcon from '@lucide/svelte/icons/cpu';
  import { getProcesses, type ProcessInfo } from '#lib/api.js';
  import { formatRSS, formatUptime, sourceLabel, sourceVariant } from '#lib/processes.js';

  let { active }: { active: boolean } = $props();

  const POLL_MS = 2000;
  let rows = $state<ProcessInfo[]>([]);
  let supported = $state(true);
  let loading = $state(false);
  let loadError = $state('');
  let hasLoaded = $state(false);
  let alive = true;

  async function poll() {
    if (!alive) return;
    try {
      const resp = await getProcesses();
      if (!alive) return;
      rows = resp.processes ?? [];
      supported = resp.supported !== false;
      hasLoaded = true;
      loadError = '';
    } catch (err) {
      if (!alive) return;
      if (!hasLoaded) {
        loadError = err instanceof Error ? err.message : 'Failed to load processes.';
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
</script>

<div class="flex h-full min-h-0 flex-col">
  <div class="flex shrink-0 items-center justify-between gap-2 border-b border-border/70 px-3 py-2">
    <div class="min-w-0">
      <div class="flex items-center gap-1.5 text-xs font-medium">
        <CpuIcon class="size-3.5 text-primary" />
        Processes
      </div>
      <p class="mt-0.5 text-[11px] text-muted-foreground">
        {hasLoaded && supported ? `${rows.length} running in the container` : 'Container process table'}
      </p>
    </div>
  </div>

  <div class="min-h-0 flex-1 overflow-y-auto">
    {#if loading && !hasLoaded}
      <div class="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground">
        <Spinner />
        Loading processes…
      </div>
    {:else if loadError && !hasLoaded}
      <div class="p-3">
        <Alert variant="destructive">
          <AlertTitle>Processes unavailable</AlertTitle>
          <AlertDescription>{loadError}</AlertDescription>
        </Alert>
      </div>
    {:else if !supported}
      <div class="p-3">
        <Alert>
          <AlertTitle class="text-xs">Not available on this host</AlertTitle>
          <AlertDescription class="text-[11px]">
            The full process list needs /proc (Linux/Docker). This daemon is running on a host
            without it.
          </AlertDescription>
        </Alert>
      </div>
    {:else if rows.length === 0}
      <Empty.Root class="h-full p-4">
        <Empty.Header>
          <Empty.Media variant="icon">
            <CpuIcon />
          </Empty.Media>
          <Empty.Title>No processes</Empty.Title>
          <Empty.Description>The container process table is empty.</Empty.Description>
        </Empty.Header>
      </Empty.Root>
    {:else}
      <ul class="divide-y divide-border/50">
        {#each rows as row (row.pid)}
          <li class="px-3 py-2">
            <div class="flex items-start gap-2">
              <span class="w-10 shrink-0 pt-0.5 text-[11px] tabular-nums text-muted-foreground">
                {row.pid}
              </span>
              <span class="min-w-0 flex-1">
                <span class="flex flex-wrap items-center gap-1.5">
                  <Badge variant={sourceVariant(row.source)} class="px-1.5 py-0 text-[10px] font-medium">
                    {sourceLabel(row.source)}
                  </Badge>
                  <span class="break-all font-mono text-[11px]" title={row.command}>
                    {row.command || '-'}
                  </span>
                </span>
                <span class="mt-0.5 block text-[11px] text-muted-foreground">
                  state {row.state || '?'} · ppid {row.ppid} · uid {row.uid >= 0 ? row.uid : '-'} ·
                  {formatRSS(row.rss_kib)} · up {formatUptime(row.uptime_secs)}
                </span>
              </span>
            </div>
          </li>
        {/each}
      </ul>
    {/if}
  </div>
</div>
