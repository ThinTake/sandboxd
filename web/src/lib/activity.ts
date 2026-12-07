// Pure helpers for the Monitor activity feed (ActivityPanel.svelte).
//
// The server emits one event per lifecycle step — tool.started followed by
// tool.completed/tool.failed sharing the same call `id`, plus standalone
// client.connected events. These helpers merge a stream of such events
// into display rows (one per call/client connection), newest first, and
// compute the stats strip. They are deliberately pure and
// re-application-safe: overlapping polls may redeliver events, and applying
// the same batch twice must neither duplicate rows nor revert a finished
// call back to "running".

export interface ActivityEvent {
  seq: number;
  id: string;
  time: string;
  kind: 'tool.started' | 'tool.completed' | 'tool.failed' | 'client.connected' | string;
  tool: string;
  client: string;
  args_summary: string;
  status: 'running' | 'succeeded' | 'failed' | string;
  duration_ms: number;
  error: string;
  result_summary: string;
}

/** One display row: a merged tool call, or a client-connection notice. */
export interface ActivityRow {
  /** Call id shared by started/completed events (merge key). */
  id: string;
  /** Sequence number of the row's first event (the started event when known). */
  seq: number;
  /** Sequence number of the most recent event merged into this row. */
  lastSeq: number;
  /** ISO timestamp of the row's first event. */
  time: string;
  kind: 'tool' | 'client';
  tool: string;
  client: string;
  args_summary: string;
  status: string;
  duration_ms: number;
  error: string;
  result_summary: string;
}

export interface ActivityStats {
  /** Total rows shown (tool calls + client connections). */
  total: number;
  running: number;
  succeeded: number;
  failed: number;
  clients: number;
  /** Tool calls by tool name, most frequent first (ties broken by name). */
  topTools: Array<{ tool: string; count: number }>;
}

function eventKey(ev: ActivityEvent): string {
  return ev.id || `seq:${ev.seq}`;
}

function rowFromEvent(ev: ActivityEvent, kind: 'tool' | 'client'): ActivityRow {
  return {
    id: eventKey(ev),
    seq: ev.seq,
    lastSeq: ev.seq,
    time: ev.time,
    kind,
    tool: ev.tool ?? '',
    client: ev.client ?? '',
    args_summary: ev.args_summary ?? '',
    status: ev.status ?? '',
    duration_ms: ev.duration_ms ?? 0,
    error: ev.error ?? '',
    result_summary: ev.result_summary ?? '',
  };
}

/** Fill still-empty metadata fields of a row from a later event for the same id. */
function fillMissing(row: ActivityRow, ev: ActivityEvent): void {
  if (!row.tool && ev.tool) row.tool = ev.tool;
  if (!row.client && ev.client) row.client = ev.client;
  if (!row.args_summary && ev.args_summary) row.args_summary = ev.args_summary;
  if (!row.result_summary && ev.result_summary) row.result_summary = ev.result_summary;
  if (!row.error && ev.error) row.error = ev.error;
  if (row.seq === 0 && ev.seq) row.seq = ev.seq;
}

/**
 * Merge `events` into `existing` rows, keyed by event id. Tool.started
 * creates a running row; tool.completed/tool.failed update it in place
 * (status, duration, error, result). A completion whose started event was
 * evicted server-side still creates its row. Re-applying already-seen
 * events is a no-op (no duplicates, terminal rows never regress to
 * running). Returns rows sorted newest-first by their first (started)
 * sequence number.
 */
export function applyActivityEvents(
  existing: readonly ActivityRow[],
  events: readonly ActivityEvent[],
): ActivityRow[] {
  const byId = new Map<string, ActivityRow>();
  for (const row of existing) {
    byId.set(row.id, { ...row });
  }

  for (const ev of events) {
    if (!ev || typeof ev !== 'object') continue;
    const key = eventKey(ev);
    if (ev.kind === 'client.connected') {
      const row = byId.get(key);
      if (!row) {
        byId.set(key, rowFromEvent(ev, 'client'));
      } else {
        row.lastSeq = Math.max(row.lastSeq, ev.seq);
      }
      continue;
    }
    if (ev.kind === 'tool.started') {
      const row = byId.get(key);
      if (!row) {
        const created = rowFromEvent(ev, 'tool');
        created.status = ev.status || 'running';
        byId.set(key, created);
      } else {
        // Keep the earliest seq as the ordering key, and never regress a
        // finished row back to running on a redelivered started event.
        if (ev.seq && (row.seq === 0 || ev.seq < row.seq)) row.seq = ev.seq;
        if (row.status === 'running' || row.status === '') {
          row.status = ev.status || 'running';
        }
        fillMissing(row, ev);
      }
      continue;
    }
    if (ev.kind === 'tool.completed' || ev.kind === 'tool.failed') {
      const status = ev.status || (ev.kind === 'tool.failed' ? 'failed' : 'succeeded');
      const row = byId.get(key);
      if (!row) {
        const created = rowFromEvent(ev, 'tool');
        created.status = status;
        byId.set(key, created);
      } else {
        row.status = status;
        row.duration_ms = ev.duration_ms ?? row.duration_ms;
        row.error = ev.error ?? '';
        row.result_summary = ev.result_summary ?? row.result_summary;
        row.lastSeq = Math.max(row.lastSeq, ev.seq);
        fillMissing(row, ev);
      }
      continue;
    }
    // Unknown kinds are ignored rather than breaking the feed.
  }

  return [...byId.values()].sort(
    (a, b) => b.seq - a.seq || b.lastSeq - a.lastSeq || (a.id < b.id ? 1 : -1),
  );
}

/** Aggregate counts for the Monitor stats strip. */
export function activityStats(rows: readonly ActivityRow[]): ActivityStats {
  let running = 0;
  let succeeded = 0;
  let failed = 0;
  let clients = 0;
  const byTool = new Map<string, number>();
  for (const row of rows) {
    if (row.kind === 'client') {
      clients++;
      continue;
    }
    if (row.status === 'running') running++;
    else if (row.status === 'succeeded') succeeded++;
    else if (row.status === 'failed') failed++;
    if (row.tool) byTool.set(row.tool, (byTool.get(row.tool) ?? 0) + 1);
  }
  const topTools = [...byTool.entries()]
    .map(([tool, count]) => ({ tool, count }))
    .sort((a, b) => b.count - a.count || (a.tool < b.tool ? -1 : a.tool > b.tool ? 1 : 0));
  return { total: rows.length, running, succeeded, failed, clients, topTools };
}

/** Highest seq in a batch (0 for an empty batch). */
export function maxEventSeq(events: readonly ActivityEvent[]): number {
  let max = 0;
  for (const ev of events) {
    if (ev && ev.seq > max) max = ev.seq;
  }
  return max;
}

/** `123 ms` below a second, `1.2 s` at/above it; `—` for invalid input. */
export function formatDuration(durationMs: number | undefined | null): string {
  if (durationMs == null || !Number.isFinite(durationMs) || durationMs < 0) return '—';
  if (durationMs < 1000) return `${Math.round(durationMs)} ms`;
  return `${(durationMs / 1000).toFixed(1)} s`;
}

/** Local `HH:MM:SS` for an ISO timestamp, or '' when unparseable. */
export function formatActivityTime(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}
