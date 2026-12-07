// Unit tests for the pure helpers in ./shellPath.ts.
// Run with `npm test` (Node's built-in test runner, type stripping on).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { formatShellPathDirs, parseShellPathDirs } from './shellPath.ts';

describe('parseShellPathDirs', () => {
  it('parses one directory per line, trimming whitespace', () => {
    assert.deepEqual(
      parseShellPathDirs('/home/agent/j2v\n  /opt/bin  \n\n/usr/local/bin\n'),
      ['/home/agent/j2v', '/opt/bin', '/usr/local/bin'],
    );
  });

  it('handles CRLF line endings', () => {
    assert.deepEqual(parseShellPathDirs('/a\r\n/b\r\n'), ['/a', '/b']);
  });

  it('accepts comma-separated entries', () => {
    assert.deepEqual(parseShellPathDirs('/home/agent/j2v, /opt/bin'), [
      '/home/agent/j2v',
      '/opt/bin',
    ]);
    assert.deepEqual(parseShellPathDirs('/a,/b\n/c'), ['/a', '/b', '/c']);
  });

  it('strips matching surrounding quotes', () => {
    assert.deepEqual(parseShellPathDirs('"/with space"\n\'/single\''), [
      '/with space',
      '/single',
    ]);
  });

  it('drops duplicates and blanks', () => {
    assert.deepEqual(parseShellPathDirs('/a\n/a\n\n/b\n/a'), ['/a', '/b']);
    assert.deepEqual(parseShellPathDirs(''), []);
    assert.deepEqual(parseShellPathDirs('  \n \n'), []);
  });
});

describe('formatShellPathDirs', () => {
  it('joins with newlines and round-trips through parse', () => {
    const dirs = ['/home/agent/j2v', '/opt/bin'];
    assert.equal(formatShellPathDirs(dirs), '/home/agent/j2v\n/opt/bin');
    assert.deepEqual(parseShellPathDirs(formatShellPathDirs(dirs)), dirs);
    assert.equal(formatShellPathDirs([]), '');
  });
});
