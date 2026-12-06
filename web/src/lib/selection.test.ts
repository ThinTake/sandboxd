// Unit tests for the pure selection / rubber-band / path helpers in
// ./selection.ts. Run with `npm test` (Node's built-in test runner).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  baseNamePath,
  isSameOrDescendantPath,
  nextSelection,
  normalizeRect,
  pathsIntersectingBand,
} from './selection.ts';

const visible = ['/w/a.txt', '/w/dir', '/w/dir/b.txt', '/w/dir/c.txt', '/w/z.txt'];

describe('nextSelection plain click', () => {
  it('single-selects, sets the anchor, and activates', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/a.txt', '/w/z.txt']),
      anchor: '/w/a.txt',
      clicked: '/w/dir/b.txt',
    });
    assert.deepEqual(result.selected, new Set(['/w/dir/b.txt']));
    assert.equal(result.anchor, '/w/dir/b.txt');
    assert.equal(result.activate, true);
  });
});

describe('nextSelection ctrl/cmd click', () => {
  it('toggles a row on without activating and moves the anchor', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/a.txt']),
      anchor: '/w/a.txt',
      clicked: '/w/z.txt',
      ctrlOrMeta: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/a.txt', '/w/z.txt']));
    assert.equal(result.anchor, '/w/z.txt');
    assert.equal(result.activate, false);
  });

  it('toggles a selected row off (anchor still moves, no activation)', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/a.txt', '/w/z.txt']),
      anchor: '/w/a.txt',
      clicked: '/w/z.txt',
      ctrlOrMeta: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/a.txt']));
    assert.equal(result.anchor, '/w/z.txt');
    assert.equal(result.activate, false);
  });
});

describe('nextSelection shift click', () => {
  it('selects the forward range from the anchor, keeping the anchor', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/z.txt']),
      anchor: '/w/a.txt',
      clicked: '/w/dir/b.txt',
      shiftKey: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/a.txt', '/w/dir', '/w/dir/b.txt']));
    assert.equal(result.anchor, '/w/a.txt');
    assert.equal(result.activate, false);
  });

  it('selects the backward range from the anchor', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/a.txt']),
      anchor: '/w/z.txt',
      clicked: '/w/dir',
      shiftKey: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/dir', '/w/dir/b.txt', '/w/dir/c.txt', '/w/z.txt']));
    assert.equal(result.anchor, '/w/z.txt');
    assert.equal(result.activate, false);
  });

  it('ranges over nested visible rows in flattened order', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(),
      anchor: '/w/dir',
      clicked: '/w/dir/c.txt',
      shiftKey: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/dir', '/w/dir/b.txt', '/w/dir/c.txt']));
    assert.equal(result.activate, false);
  });

  it('shift with no anchor falls back to plain click with activation', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/z.txt']),
      anchor: null,
      clicked: '/w/dir/b.txt',
      shiftKey: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/dir/b.txt']));
    assert.equal(result.anchor, '/w/dir/b.txt');
    assert.equal(result.activate, true);
  });

  it('shift with an anchor that is no longer visible falls back to plain click', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(),
      anchor: '/w/gone.txt',
      clicked: '/w/z.txt',
      shiftKey: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/z.txt']));
    assert.equal(result.anchor, '/w/z.txt');
    assert.equal(result.activate, true);
  });

  it('ctrl+shift unions the range with the prior selection', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/z.txt']),
      anchor: '/w/a.txt',
      clicked: '/w/dir',
      ctrlOrMeta: true,
      shiftKey: true,
    });
    assert.deepEqual(result.selected, new Set(['/w/z.txt', '/w/a.txt', '/w/dir']));
    assert.equal(result.anchor, '/w/a.txt');
    assert.equal(result.activate, false);
  });
});

describe('nextSelection edge cases', () => {
  it('clicked path not in the visible list is a no-op', () => {
    const result = nextSelection({
      visiblePaths: visible,
      selected: new Set(['/w/a.txt']),
      anchor: '/w/a.txt',
      clicked: '/w/not-visible.txt',
    });
    assert.deepEqual(result.selected, new Set(['/w/a.txt']));
    assert.equal(result.anchor, '/w/a.txt');
    assert.equal(result.activate, false);
  });
});

describe('rubber-band geometry', () => {
  const rows = [
    { path: '/w/a', rect: { left: 0, top: 0, right: 100, bottom: 20 } },
    { path: '/w/b', rect: { left: 0, top: 20, right: 100, bottom: 40 } },
    { path: '/w/c', rect: { left: 0, top: 40, right: 100, bottom: 60 } },
  ];

  it('normalizeRect orders opposite corners', () => {
    assert.deepEqual(normalizeRect(50, 60, 10, 20), { left: 10, top: 20, right: 50, bottom: 60 });
    assert.deepEqual(normalizeRect(10, 20, 50, 60), { left: 10, top: 20, right: 50, bottom: 60 });
  });

  it('selects every row intersecting the band, in row order', () => {
    const band = normalizeRect(10, 10, 90, 45);
    assert.deepEqual(pathsIntersectingBand(band, rows), ['/w/a', '/w/b', '/w/c']);
  });

  it('a band between rows (or only touching an edge) selects nothing', () => {
    // Band ends exactly where row b begins: touching edges do not count.
    const band = normalizeRect(10, 35, 90, 40);
    assert.deepEqual(pathsIntersectingBand(band, rows), ['/w/b']);
    const empty = normalizeRect(200, 200, 300, 300);
    assert.deepEqual(pathsIntersectingBand(empty, rows), []);
  });
});

describe('isSameOrDescendantPath', () => {
  it('matches the path itself and descendants on segment boundaries', () => {
    assert.equal(isSameOrDescendantPath('/w/dir', '/w/dir'), true);
    assert.equal(isSameOrDescendantPath('/w/dir', '/w/dir/sub/file.txt'), true);
    assert.equal(isSameOrDescendantPath('/w/dir', '/w/dir2/file.txt'), false);
    assert.equal(isSameOrDescendantPath('/w/dir', '/w/other'), false);
  });

  it('handles trailing slashes and backslash separators', () => {
    assert.equal(isSameOrDescendantPath('/w/dir/', '/w/dir/sub'), true);
    assert.equal(isSameOrDescendantPath('C:\\w\\dir', 'C:\\w\\dir\\sub'), true);
  });
});

describe('baseNamePath', () => {
  it('returns the final component for both separator styles', () => {
    assert.equal(baseNamePath('/w/dir/file.txt'), 'file.txt');
    assert.equal(baseNamePath('C:\\w\\file.txt'), 'file.txt');
    assert.equal(baseNamePath('/w/dir/'), 'dir');
    assert.equal(baseNamePath('file.txt'), 'file.txt');
  });
});
