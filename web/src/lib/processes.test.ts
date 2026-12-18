// Unit tests for the pure process-row display helpers in ./processes.ts.

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { formatRSS, formatUptime, sourceLabel, sourceVariant } from './processes.ts';

describe('sourceLabel / sourceVariant', () => {
  it('labels known sources', () => {
    assert.equal(sourceLabel('terminal'), 'Terminal');
    assert.equal(sourceLabel('mcp-shell'), 'MCP shell');
    assert.equal(sourceLabel('mcp'), 'MCP');
    assert.equal(sourceLabel('sandboxd'), 'sandboxd');
    assert.equal(sourceLabel('system'), 'System');
  });
  it('falls back to the raw value, System for empty', () => {
    assert.equal(sourceLabel('weird'), 'weird');
    assert.equal(sourceLabel(''), 'System');
  });
  it('variants: terminal secondary, MCP default, rest outline', () => {
    assert.equal(sourceVariant('terminal'), 'secondary');
    assert.equal(sourceVariant('mcp-shell'), 'default');
    assert.equal(sourceVariant('mcp'), 'default');
    assert.equal(sourceVariant('sandboxd'), 'outline');
    assert.equal(sourceVariant('system'), 'outline');
  });
});

describe('formatUptime', () => {
  it('formats seconds, minutes, hours', () => {
    assert.equal(formatUptime(0), '0s');
    assert.equal(formatUptime(42), '42s');
    assert.equal(formatUptime(65), '1m 05s');
    assert.equal(formatUptime(3661), '1h 1m');
  });
  it('unknown -> -', () => {
    assert.equal(formatUptime(-1), '-');
    assert.equal(formatUptime(Number.NaN), '-');
  });
});

describe('formatRSS', () => {
  it('formats KiB below 1 MiB, MiB above', () => {
    assert.equal(formatRSS(512), '512 KiB');
    assert.equal(formatRSS(1536), '1.5 MiB');
    assert.equal(formatRSS(1024), '1.0 MiB');
  });
  it('unknown -> -', () => {
    assert.equal(formatRSS(-1), '-');
  });
});
