<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { clearActivity, getActivity } from '../lib/api';
  import {
    activityStats,
    applyActivityEvents,
    formatActivityTime,
    formatDuration,
    type ActivityRow,
  } from '../lib/activity';

  let { onClose }: { onClose: () => void } = $props();

  const POLL_MS = 2000;

  let rows = $state<ActivityRow[]>([]);
  let latestSeq = $state(0);
  let expanded = $state<Record<string, boolean>>({});
  let timer: ReturnType<typeof setInterval> | undefined;
  let alive = false;

  const stats = $derived(activityStats(rows));
  const topToolsText = $derived(
    stats.topTools.slice(0, 3).map((t) => `${t.tool} ×${t.count}`).join(' · '),
  );

  async function poll(initial: boolean) {
    try {
      const resp = initial ? await getActivity(0, 200) : await getActivity(latestSeq, 200);
      if (!alive) return;
      rows = applyActivityEvents(rows, resp.events ?? []);
      if (typeof resp.latest_seq === 'number') latestSeq = resp.latest_seq;
    } catch {
      // Ignore poll errors silently and keep the last loaded state.
    }
  }

  onMount(() => {
    alive = true;
    void poll(true);
    timer = setInterval(() => void poll(false), POLL_MS);
  });

  onDestroy(() => {
    alive = false;
    if (timer !== undefined) clearInterval(timer);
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
    } catch {
      // Keep the local list if the clear request fails.
      return;
    }
    if (!alive) return;
    rows = [];
    expanded = {};
  }
</script>

<aside class="drawer" aria-label="Agent activity monitor">
  <div class="drawer-header">
    <span class="title">Monitor</span>
    <span class="header-actions">
      <button type="button" onclick={() => void clear()}>Clear</button>
      <button type="button" aria-label="Close monitor" onclick={onClose}>×</button>
    </span>
  </div>
  <div class="stats">
    <span>Total {stats.total}</span>
    <span>Running {stats.running}</span>
    <span>Failed {stats.failed}</span>
    {#if topToolsText}
      <span class="top-tools">{topToolsText}</span>
    {/if}
  </div>
  {#if rows.length === 0}
    <p class="empty">No agent activity yet — MCP tool calls will appear here.</p>
  {:else}
    <ul class="rows">
      {#each rows as row (row.id)}
        <li>
          {#if row.kind === 'client'}
            <div class="row client-row">
              <span class="time">{formatActivityTime(row.time)}</span>
              <span class="client-label">🔌 client connected — {row.client || row.args_summary}</span>
            </div>
          {:else}
            <button
              type="button"
              class="row"
              aria-expanded={!!expanded[row.id]}
              onclick={() => toggle(row.id)}
            >
              <span class="time">{formatActivityTime(row.time)}</span>
              <span class="badge {row.status}">{row.status}</span>
              <span class="tool">{row.tool}</span>
              {#if row.client}
                <span class="client">{row.client}</span>
              {/if}
              {#if row.status !== 'running'}
                <span class="duration">{formatDuration(row.duration_ms)}</span>
              {/if}
            </button>
            {#if expanded[row.id]}
              <pre class="details">{detailText(row)}</pre>
            {/if}
          {/if}
        </li>
      {/each}
    </ul>
  {/if}
</aside>

<style>
  .drawer {
    position: fixed;
    top: 37px;
    right: 0;
    bottom: 0;
    width: 380px;
    max-width: 92vw;
    z-index: 40;
    display: flex;
    flex-direction: column;
    background: #141414;
    border-left: 1px solid #333;
    box-shadow: -8px 0 24px rgba(0, 0, 0, 0.45);
  }
  .drawer-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.5rem 0.7rem;
    border-bottom: 1px solid #333;
    background: #1b1b1b;
  }
  .title {
    font-weight: 700;
  }
  .header-actions {
    display: flex;
    gap: 0.4rem;
  }
  .stats {
    display: flex;
    flex-wrap: wrap;
    gap: 0.3rem 0.9rem;
    padding: 0.45rem 0.7rem;
    border-bottom: 1px solid #2b2b2b;
    color: #bdbdbd;
    font-size: 0.78rem;
  }
  .top-tools {
    color: #e6e6e6;
  }
  .empty {
    padding: 0.8rem;
    color: #9a9a9a;
    font-size: 0.85rem;
  }
  .rows {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.35rem 0.55rem;
    width: 100%;
    padding: 0.45rem 0.7rem;
    border: none;
    border-bottom: 1px solid #2b2b2b;
    border-radius: 0;
    background: transparent;
    text-align: left;
    font-size: 0.8rem;
  }
  button.row {
    cursor: pointer;
  }
  button.row:hover {
    background: #222;
  }
  .row.client-row {
    color: #9db8d8;
    cursor: default;
  }
  .time {
    color: #8a8a8a;
    font-variant-numeric: tabular-nums;
    flex: none;
  }
  .badge {
    flex: none;
    padding: 0.05rem 0.4rem;
    border-radius: 999px;
    font-size: 0.68rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.02em;
  }
  .badge.running {
    background: #1e3a5f;
    color: #7fb3ff;
    animation: pulse 1.2s ease-in-out infinite;
  }
  .badge.succeeded {
    background: #14401f;
    color: #7ee2a0;
  }
  .badge.failed {
    background: #4a1518;
    color: #ff9a9a;
  }
  @keyframes pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.45;
    }
  }
  .tool {
    font-weight: 700;
    word-break: break-all;
  }
  .client {
    color: #9a9a9a;
  }
  .duration {
    margin-left: auto;
    color: #bdbdbd;
    font-variant-numeric: tabular-nums;
    flex: none;
  }
  .client-label {
    word-break: break-all;
  }
  .details {
    margin: 0;
    padding: 0.5rem 0.7rem;
    border-bottom: 1px solid #2b2b2b;
    background: #101010;
    color: #cfcfcf;
    font-size: 0.72rem;
    line-height: 1.45;
    white-space: pre-wrap;
    word-break: break-word;
  }
</style>
