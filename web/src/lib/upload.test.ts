// Unit tests for the pure upload/drag-and-drop helpers in ./upload.ts.
// Run with `npm test` (Node's built-in test runner, type stripping on).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { joinDropPath, resolveDropDir, uploadPercent } from './upload.ts';

describe('uploadPercent', () => {
  it('computes a rounded percentage', () => {
    assert.equal(uploadPercent(0, 100), 0);
    assert.equal(uploadPercent(50, 100), 50);
    assert.equal(uploadPercent(1, 3), 33);
    assert.equal(uploadPercent(2, 3), 67);
    assert.equal(uploadPercent(100, 100), 100);
  });

  it('clamps to 0..100', () => {
    assert.equal(uploadPercent(-5, 100), 0);
    assert.equal(uploadPercent(150, 100), 100);
  });

  it('returns 0 when the total is unknown or invalid', () => {
    assert.equal(uploadPercent(10, 0), 0);
    assert.equal(uploadPercent(10, -1), 0);
    assert.equal(uploadPercent(Number.NaN, 100), 0);
    assert.equal(uploadPercent(10, Number.NaN), 0);
  });
});

describe('resolveDropDir', () => {
  it('uses the folder itself for folder rows', () => {
    assert.equal(resolveDropDir({ path: '/w/src', isDir: true }, '/w'), '/w/src');
    assert.equal(resolveDropDir({ path: 'C:\\w\\src', isDir: true }, 'C:\\w'), 'C:\\w\\src');
  });

  it('uses the parent for file rows', () => {
    assert.equal(resolveDropDir({ path: '/w/src/main.go', isDir: false }, '/w'), '/w/src');
    assert.equal(resolveDropDir({ path: 'C:\\w\\src\\main.go', isDir: false }, 'C:\\w'), 'C:\\w\\src');
  });

  it('falls back to the current directory when not over a row', () => {
    assert.equal(resolveDropDir(null, '/w/src'), '/w/src');
  });
});

describe('joinDropPath', () => {
  it('joins with the directory separator style', () => {
    assert.equal(joinDropPath('/w', 'images'), '/w/images');
    assert.equal(joinDropPath('C:\\w', 'images'), 'C:\\w\\images');
  });

  it('does not double separators', () => {
    assert.equal(joinDropPath('/w/', 'images'), '/w/images');
    assert.equal(joinDropPath('C:\\w\\', 'images'), 'C:\\w\\images');
  });

  it('keeps a root directory', () => {
    assert.equal(joinDropPath('/', 'images'), '/images');
  });
});
