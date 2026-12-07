// Unit tests for the pure helpers in ./activity.ts.
// Run with `npm test` (Node's built-in test runner, type stripping on).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  applyActivityEvents,
  activityStats,
  formatActivityTime,
  formatDuration,
  maxEventSeq,
  type ActivityEvent,
} from './activity.ts';

function ev(partial: Partial<ActivityEvent>): ActivityEvent {
  return {
    seq: 0,
    id: '',
    time: '2026-01-02T03:04:05Z',
    kind: 'tool.started',
    tool: '',
    client: '',
    args_summary: '',
    status: '',
    duration_ms: 0,
    error: '',
    result_summary: '',
    ...partial,
  };
}

describe('applyActivityEvents: merge by id', () => {
  it('merges started -> completed into one succeeded row', () => {
    const started = ev({
      seq: 1, id: 'call-1', kind: 'tool.started', tool: 'shell',
      client: 'my-client 0.1.0', args_summary: 'command=echo hi', status: 'running',
    });
    const running = applyActivityEvents([], [started]);
    assert.equal(running.length, 1);
    assert.equal(running[0].status, 'running');
    assert.equal(running[0].tool, 'shell');

    const completed = ev({
      seq: 2, id: 'call-1', kind: 'tool.completed', tool: 'shell',
      client: 'my-client 0.1.0', args_summary: 'command=echo hi',
      status: 'succeeded', duration_ms: 123, result_summary: 'hi\n',
    });
    const done = applyActivityEvents(running, [completed]);
    assert.equal(done.length, 1);
    assert.equal(done[0].status, 'succeeded');
    assert.equal(done[0].duration_ms, 123);
    assert.equal(done[0].result_summary, 'hi\n');
    assert.equal(done[0].args_summary, 'command=echo hi');
    assert.equal(done[0].seq, 1);
    assert.equal(done[0].lastSeq, 2);
  });

  it('creates a row from a completion whose started event is gone', () => {
    const rows = applyActivityEvents([], [
      ev({ seq: 9, id: 'call-9', kind: 'tool.failed', tool: 'read', status: 'failed', error: 'nope' }),
    ]);
    assert.equal(rows.length, 1);
    assert.equal(rows[0].status, 'failed');
    assert.equal(rows[0].error, 'nope');
    assert.equal(rows[0].seq, 9);
  });

  it('keeps client.connected as its own row kind', () => {
    const rows = applyActivityEvents([], [
      ev({ seq: 1, id: 'client-1', kind: 'client.connected', client: 'my-client 0.1.0', args_summary: 'my-client 0.1.0' }),
    ]);
    assert.equal(rows.length, 1);
    assert.equal(rows[0].kind, 'client');
    assert.equal(rows[0].client, 'my-client 0.1.0');
    assert.equal(rows[0].tool, '');
  });

  it('ignores unknown kinds', () => {
    const rows = applyActivityEvents([], [ev({ seq: 1, id: 'x-1', kind: 'something.else' })]);
    assert.deepEqual(rows, []);
  });
});

describe('applyActivityEvents: ordering and overlap', () => {
  it('orders newest-first by started seq', () => {
    const rows = applyActivityEvents([], [
      ev({ seq: 1, id: 'call-1', kind: 'tool.started', tool: 'shell', status: 'running' }),
      ev({ seq: 2, id: 'call-2', kind: 'tool.started', tool: 'read', status: 'running' }),
      ev({ seq: 3, id: 'call-1', kind: 'tool.completed', tool: 'shell', status: 'succeeded' }),
    ]);
    assert.deepEqual(rows.map((r) => r.id), ['call-2', 'call-1']);
  });

  it('does not duplicate rows or regress status on overlapping polls', () => {
    const batch = [
      ev({ seq: 1, id: 'call-1', kind: 'tool.started', tool: 'shell', status: 'running' }),
      ev({ seq: 2, id: 'call-1', kind: 'tool.failed', tool: 'shell', status: 'failed', error: 'boom' }),
      ev({ seq: 3, id: 'client-3', kind: 'client.connected', client: 'c 1', args_summary: 'c 1' }),
    ];
    const once = applyActivityEvents([], batch);
    const twice = applyActivityEvents(once, batch);
    assert.equal(twice.length, 2);
    const call = twice.find((r) => r.id === 'call-1');
    assert.equal(call?.status, 'failed');
    assert.equal(call?.error, 'boom');
  });

  it('fills completion-only rows when the started event arrives late', () => {
    const completed = ev({
      seq: 5, id: 'call-5', kind: 'tool.completed', status: 'succeeded', duration_ms: 7,
    });
    const started = ev({
      seq: 4, id: 'call-5', kind: 'tool.started', tool: 'write',
      args_summary: 'path=a.txt', status: 'running',
    });
    const rows = applyActivityEvents(applyActivityEvents([], [completed]), [started]);
    assert.equal(rows.length, 1);
    assert.equal(rows[0].status, 'succeeded');
    assert.equal(rows[0].tool, 'write');
    assert.equal(rows[0].args_summary, 'path=a.txt');
    assert.equal(rows[0].seq, 4);
  });
});

describe('activityStats', () => {
  it('counts running, failed, succeeded and ranks tools', () => {
    const rows = applyActivityEvents([], [
      ev({ seq: 1, id: 'client-1', kind: 'client.connected', client: 'c 1', args_summary: 'c 1' }),
      ev({ seq: 2, id: 'call-2', kind: 'tool.started', tool: 'shell', status: 'running' }),
      ev({ seq: 3, id: 'call-3', kind: 'tool.started', tool: 'shell', status: 'running' }),
      ev({ seq: 4, id: 'call-3', kind: 'tool.completed', tool: 'shell', status: 'succeeded' }),
      ev({ seq: 5, id: 'call-5', kind: 'tool.started', tool: 'read', status: 'running' }),
      ev({ seq: 6, id: 'call-5', kind: 'tool.failed', tool: 'read', status: 'failed', error: 'x' }),
      ev({ seq: 7, id: 'call-7', kind: 'tool.started', tool: 'read', status: 'running' }),
    ]);
    const stats = activityStats(rows);
    assert.equal(stats.total, 5);
    assert.equal(stats.clients, 1);
    assert.equal(stats.running, 2);
    assert.equal(stats.succeeded, 1);
    assert.equal(stats.failed, 1);
    assert.deepEqual(stats.topTools, [
      { tool: 'read', count: 2 },
      { tool: 'shell', count: 2 },
    ]);
  });

  it('handles no rows', () => {
    const stats = activityStats([]);
    assert.deepEqual(stats, { total: 0, running: 0, succeeded: 0, failed: 0, clients: 0, topTools: [] });
  });
});

describe('formatDuration / formatActivityTime / maxEventSeq', () => {
  it('formats milliseconds and seconds', () => {
    assert.equal(formatDuration(0), '0 ms');
    assert.equal(formatDuration(123), '123 ms');
    assert.equal(formatDuration(999), '999 ms');
    assert.equal(formatDuration(1000), '1.0 s');
    assert.equal(formatDuration(1234), '1.2 s');
    assert.equal(formatDuration(60000), '60.0 s');
    assert.equal(formatDuration(-1), '—');
    assert.equal(formatDuration(undefined), '—');
    assert.equal(formatDuration(Number.NaN), '—');
  });

  it('formats local HH:MM:SS', () => {
    // No zone designator: parsed as local time, so this is timezone-stable.
    assert.equal(formatActivityTime('2026-01-02T03:04:05'), '03:04:05');
    assert.equal(formatActivityTime('not-a-date'), '');
  });

  it('computes the max seq', () => {
    assert.equal(maxEventSeq([]), 0);
    assert.equal(maxEventSeq([ev({ seq: 3 }), ev({ seq: 9 }), ev({ seq: 4 })]), 9);
  });
});
