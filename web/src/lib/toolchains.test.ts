// Unit tests for the pure toolchain-install display helpers.

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { logLines, toolchainLabel } from './toolchains.ts';

describe('logLines', () => {
  it('splits on LF and keeps order', () => {
    assert.deepEqual(logLines('one\ntwo\n'), ['one', 'two']);
  });
  it('splits curl progress on CR', () => {
    assert.deepEqual(logLines('a\r45%\r90%\r100%\n done'), ['a', '45%', '90%', '100%', ' done']);
  });
  it('caps to the last max lines and handles empty', () => {
    assert.equal(logLines('1\n2\n3\n4', 2).join(','), '3,4');
    assert.deepEqual(logLines(''), []);
  });
});

describe('toolchainLabel', () => {
  it('labels known toolchains, passes through unknown', () => {
    assert.equal(toolchainLabel('go'), 'Go');
    assert.equal(toolchainLabel('node'), 'Node.js');
    assert.equal(toolchainLabel('rust'), 'Rust');
    assert.equal(toolchainLabel('bun'), 'Bun');
    assert.equal(toolchainLabel('zig'), 'zig');
  });
});
