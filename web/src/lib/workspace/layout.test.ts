// Unit tests for the pure HorizonLayout config helpers (run with `npm test`).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  addView,
  closeTargets,
  firstActiveViewId,
  flattenViewIds,
  orderPinnedTabs,
  sanitizeLayout,
  splitWithView,
} from './layout.ts';
import type { LayoutConfig, TabGroupConfig } from 'horizon-layout';

function group(tabs: string[], active = 0): TabGroupConfig {
  return { tabs: tabs as [string, ...string[]], activeTabIndex: active };
}

describe('addView', () => {
  it('creates a root group when the layout is empty', () => {
    const config: LayoutConfig = {};
    addView(config, 'v1');
    assert.deepEqual(config.root, { tabs: ['v1'], activeTabIndex: 0 });
  });

  it('appends to the preferred group and activates the new view', () => {
    const config: LayoutConfig = {
      root: {
        direction: 'horizontal',
        views: [group(['a'], 0), group(['b'], 0)],
        splitPoints: [0.5],
      },
    };
    addView(config, 'c', 'a');
    const left = (config.root as any).views[0] as TabGroupConfig;
    assert.deepEqual(left.tabs, ['a', 'c']);
    assert.equal(left.activeTabIndex, 1);
  });

  it('falls back to the first group when the preferred view is unknown', () => {
    const config: LayoutConfig = { root: group(['a'], 0) };
    addView(config, 'b', 'missing');
    assert.deepEqual((config.root as TabGroupConfig).tabs, ['a', 'b']);
  });
});

describe('splitWithView', () => {
  it('splits a single-tab root into two groups holding the same document views', () => {
    const config: LayoutConfig = { root: group(['v1'], 0) };
    assert.equal(splitWithView(config, 'v1', 'v2', 'right'), true);
    const root = config.root as any;
    assert.equal(root.direction, 'horizontal');
    assert.deepEqual(root.splitPoints, [0.5]);
    assert.deepEqual(root.views[0].tabs, ['v1']);
    assert.deepEqual(root.views[1].tabs, ['v2']);
    assert.equal(root.views[1].activeTabIndex, 0);
  });

  it('splits left with the new pane before the source group', () => {
    const config: LayoutConfig = { root: group(['v1'], 0) };
    assert.equal(splitWithView(config, 'v1', 'v2', 'left'), true);
    const root = config.root as any;
    assert.equal(root.direction, 'horizontal');
    assert.deepEqual(root.views[0].tabs, ['v2']);
    assert.deepEqual(root.views[1].tabs, ['v1']);
  });

  it('inserts a left sibling before the source pane in an existing row', () => {
    const config: LayoutConfig = {
      root: {
        direction: 'horizontal',
        views: [group(['a'], 0), group(['b'], 0)],
        splitPoints: [0.5],
      },
    };
    assert.equal(splitWithView(config, 'b', 'b2', 'left'), true);
    const root = config.root as any;
    assert.deepEqual(root.views.map((v: TabGroupConfig) => v.tabs), [['a'], ['b2'], ['b']]);
    assert.deepEqual(root.splitPoints, [0.5, 0.75]);
  });

  it('creates a vertical split for down', () => {
    const config: LayoutConfig = { root: group(['v1'], 0) };
    splitWithView(config, 'v1', 'v2', 'down');
    assert.equal((config.root as any).direction, 'vertical');
  });

  it('adds a sibling when the parent split already runs along the split axis', () => {
    const config: LayoutConfig = {
      root: {
        direction: 'horizontal',
        views: [group(['a'], 0), group(['b'], 0)],
        splitPoints: [0.5],
      },
    };
    assert.equal(splitWithView(config, 'a', 'a2', 'right'), true);
    const root = config.root as any;
    assert.equal(root.views.length, 3);
    assert.equal(root.splitPoints.length, 2);
    assert.equal(root.splitPoints[0], 0.25);
    assert.deepEqual(root.views[1].tabs, ['a2']);
    assert.deepEqual(root.views[2].tabs, ['b']);
  });

  it('nests a perpendicular split around the source group only', () => {
    const config: LayoutConfig = {
      root: {
        direction: 'horizontal',
        views: [group(['a'], 0), group(['b'], 0)],
        splitPoints: [0.5],
      },
    };
    assert.equal(splitWithView(config, 'b', 'b2', 'down'), true);
    const root = config.root as any;
    assert.equal(root.views.length, 2);
    assert.equal(root.views[1].direction, 'vertical');
    assert.deepEqual(root.views[1].views[0].tabs, ['b']);
    assert.deepEqual(root.views[1].views[1].tabs, ['b2']);
  });

  it('returns false without a root or unknown source so callers can fall back', () => {
    assert.equal(splitWithView({}, 'v1', 'v2', 'right'), false);
    assert.equal(splitWithView({ root: group(['a'], 0) }, 'nope', 'v2', 'right'), false);
  });
});

describe('closeTargets', () => {
  it('returns the tabs on the requested side or all other tabs', () => {
    assert.deepEqual(closeTargets(['a', 'b', 'c'], 'b', 'left'), ['a']);
    assert.deepEqual(closeTargets(['a', 'b', 'c'], 'b', 'right'), ['c']);
    assert.deepEqual(closeTargets(['a', 'b', 'c'], 'b', 'others'), ['a', 'c']);
    assert.deepEqual(closeTargets(['a'], 'a', 'others'), []);
    assert.deepEqual(closeTargets(['a'], 'missing', 'left'), []);
  });

  it('skips pinned tabs for bulk close actions', () => {
    const pinned = new Set(['a', 'c']);
    const isPinned = (id: string) => pinned.has(id);
    assert.deepEqual(closeTargets(['a', 'b', 'c'], 'b', 'left', isPinned), []);
    assert.deepEqual(closeTargets(['a', 'b', 'c'], 'b', 'others', isPinned), []);
    assert.deepEqual(closeTargets(['a', 'b', 'c'], 'b', 'right', isPinned), []);
    assert.deepEqual(closeTargets(['a', 'b', 'c', 'd'], 'd', 'left', isPinned), ['b']);
  });
});

describe('orderPinnedTabs', () => {
  it('moves pinned tabs to the start while keeping order and the active tab selected', () => {
    const config: LayoutConfig = {
      root: group(['a', 'b', 'c', 'd'], 2),
    };
    const pinned = new Set(['b', 'd']);
    assert.equal(orderPinnedTabs(config, (id) => pinned.has(id)), true);
    const root = config.root as TabGroupConfig;
    assert.deepEqual(root.tabs, ['b', 'd', 'a', 'c']);
    assert.equal(root.tabs[root.activeTabIndex], 'c');
    assert.equal(orderPinnedTabs(config, (id) => pinned.has(id)), false);
  });

  it('orders tabs in nested groups and is a no-op on empty layouts', () => {
    const config: LayoutConfig = {
      root: {
        direction: 'horizontal',
        views: [group(['a', 'b'], 0), group(['c'], 0)],
        splitPoints: [0.5],
      },
    };
    assert.equal(orderPinnedTabs(config, (id) => id === 'b'), true);
    assert.deepEqual(((config.root as any).views[0] as TabGroupConfig).tabs, ['b', 'a']);
    assert.equal(orderPinnedTabs({}, () => true), false);
  });
});

describe('flattenViewIds / firstActiveViewId / sanitizeLayout', () => {
  it('lists all views in tree order and finds the first active view', () => {
    const config: LayoutConfig = {
      root: {
        direction: 'vertical',
        views: [group(['a', 'b'], 1), group(['c'], 0)],
        splitPoints: [0.4],
      },
    };
    assert.deepEqual(flattenViewIds(config), ['a', 'b', 'c']);
    assert.equal(firstActiveViewId(config), 'b');
  });

  it('drops floating groups, popouts, and maximized views', () => {
    const config = {
      root: group(['a']),
      floating: [{ tabs: ['f'], activeTabIndex: 0, rect: { x: 0, y: 0, width: 100, height: 100 } }],
      popouts: ['p'],
      maximizedView: 'a',
    } as LayoutConfig;
    const clean = sanitizeLayout(config);
    assert.deepEqual(Object.keys(clean), ['root']);
  });

  it('returns null when there is no layout', () => {
    assert.equal(firstActiveViewId({}), null);
  });
});
