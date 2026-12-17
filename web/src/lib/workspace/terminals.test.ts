// Unit tests for pure terminal tab ordering/neighbour helpers (`npm test`).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { neighbourAfterRemoval, sortTerminalInfos } from './terminals.ts';
import type { TerminalInfo } from '../api.ts';

function info(id: string, created: string): TerminalInfo {
  return {
    id,
    title: id,
    created_at: created,
    cwd: '/workspace',
    status: 'running',
    cols: 80,
    rows: 24,
  };
}

describe('sortTerminalInfos', () => {
  it('keeps saved order and puts unseen sessions after it oldest-first', () => {
    const list = [info('c', '2026-01-03'), info('a', '2026-01-01'), info('b', '2026-01-02')];
    const sorted = sortTerminalInfos(list, ['b', 'a', 'gone']);
    assert.deepEqual(
      sorted.map((t) => t.id),
      ['b', 'a', 'c'],
    );
  });

  it('orders everything oldest-first when no saved order exists', () => {
    const list = [info('future', '2026-01-02'), info('old', '2026-01-01')];
    assert.deepEqual(
      sortTerminalInfos(list, []).map((t) => t.id),
      ['old', 'future'],
    );
  });
});

describe('neighbourAfterRemoval', () => {
  it('prefers the right neighbour, then the left, then the first remaining', () => {
    assert.equal(neighbourAfterRemoval(['a', 'b', 'c'], 'b'), 'c');
    assert.equal(neighbourAfterRemoval(['a', 'b', 'c'], 'c'), 'b');
    assert.equal(neighbourAfterRemoval(['a', 'b', 'c'], 'a'), 'b');
    assert.equal(neighbourAfterRemoval(['only'], 'only'), null);
  });

  it('falls back to the first remaining session for an unknown id', () => {
    assert.equal(neighbourAfterRemoval(['a', 'b'], 'missing'), 'a');
  });
});
