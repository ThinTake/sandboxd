// Pure helpers for the HorizonLayout config tree used by the editor area.
// Mutating functions operate on a config the caller owns (normally a
// $state.snapshot clone) so callers can validate before committing.
// Only types are imported from horizon-layout, keeping this module runnable
// under plain Node tests (no Svelte compilation needed).

import type {
  Id,
  LayoutConfig,
  NodeConfig,
  SplitConfig,
  TabGroupConfig,
} from 'horizon-layout';

export const LAYOUT_OPTIONS = {
  minWidthRatio: 0.12,
  minHeightRatio: 0.15,
  maxDepth: 6,
} as const;

export type SplitSide = 'right' | 'down';

interface ParentEntry {
  parent: SplitConfig;
  index: number;
}

function isSplit(node: NodeConfig): node is SplitConfig {
  return 'splitPoints' in node;
}

function isTabGroup(node: NodeConfig): node is TabGroupConfig {
  return !isSplit(node);
}

export function findGroup(config: LayoutConfig, id: Id): TabGroupConfig | undefined {
  const walk = (node: NodeConfig): TabGroupConfig | undefined => {
    if (isTabGroup(node)) return node.tabs.includes(id) ? node : undefined;
    for (const child of node.views) {
      const found = walk(child);
      if (found) return found;
    }
    return undefined;
  };
  return config.root ? walk(config.root) : undefined;
}

export function firstTabGroup(node: NodeConfig | undefined): TabGroupConfig | undefined {
  if (!node) return undefined;
  if (isTabGroup(node)) return node;
  return firstTabGroup(node.views[0]);
}

export function flattenViewIds(config: LayoutConfig, out: string[] = []): string[] {
  const walk = (node: NodeConfig) => {
    if (isTabGroup(node)) {
      out.push(...node.tabs);
      return;
    }
    for (const child of node.views) walk(child);
  };
  if (config.root) walk(config.root);
  return out;
}

/** First active view in the docked tree, used when the focused view vanished. */
export function firstActiveViewId(config: LayoutConfig): string | null {
  const walk = (node: NodeConfig): string | null => {
    if (isTabGroup(node)) {
      return node.tabs[node.activeTabIndex] ?? node.tabs[0] ?? null;
    }
    for (const child of node.views) {
      const found = walk(child);
      if (found) return found;
    }
    return null;
  };
  return config.root ? walk(config.root) : null;
}

/**
 * Strip layout features this app does not expose (floating groups, browser
 * popouts, maximized views). Kept as a sanitizer because saved state must
 * never leave a view in a place the workbench can't render.
 */
export function sanitizeLayout(config: LayoutConfig): LayoutConfig {
  const next: LayoutConfig = {};
  if (config.root) next.root = config.root;
  return next;
}

function buildParentMap(root: NodeConfig): Map<TabGroupConfig, ParentEntry> {
  const map = new Map<TabGroupConfig, ParentEntry>();
  const walk = (node: NodeConfig) => {
    if (!isSplit(node)) return;
    node.views.forEach((child, index) => {
      if (isTabGroup(child)) map.set(child, { parent: node, index });
      else walk(child);
    });
  };
  walk(root);
  return map;
}

/**
 * Append a new view to the group holding `preferredViewId`, or to the first
 * docked group, or make it the root. Mutates `config`.
 */
export function addView(config: LayoutConfig, viewId: Id, preferredViewId?: Id | null): void {
  const preferred = preferredViewId ? findGroup(config, preferredViewId) : undefined;
  const group = preferred ?? firstTabGroup(config.root);
  if (!group) {
    config.root = { tabs: [viewId], activeTabIndex: 0 };
    return;
  }
  group.tabs.push(viewId);
  group.activeTabIndex = group.tabs.length - 1;
}

/**
 * Duplicate-style split: keep the source group intact and add a new
 * single-tab group beside it, so one document can be shown in both groups.
 * Mutates `config`; returns false when there is no source group to split
 * (the caller then falls back to addView).
 */
export function splitWithView(
  config: LayoutConfig,
  sourceViewId: Id,
  newViewId: Id,
  side: SplitSide,
): boolean {
  const root = config.root;
  if (!root) return false;
  const group = findGroup(config, sourceViewId);
  if (!group) return false;

  const direction = side === 'right' ? 'horizontal' : 'vertical';
  const newGroup: TabGroupConfig = { tabs: [newViewId], activeTabIndex: 0 };
  if (root === group) {
    config.root = {
      direction,
      views: [group, newGroup],
      splitPoints: [0.5],
    };
    return true;
  }

  const parents = buildParentMap(root);
  const entry = parents.get(group);
  if (!entry) {
    config.root = { direction, views: [group, newGroup], splitPoints: [0.5] };
    return true;
  }
  const parent = entry.parent;
  if (parent.direction === direction) {
    // New pane goes after the source pane, splitting its existing share in half.
    parent.views.splice(entry.index + 1, 0, newGroup);
    const left = parent.splitPoints[entry.index - 1] ?? 0;
    const right = parent.splitPoints[entry.index] ?? 1;
    const mid = Math.round(((left + right) / 2) * 10000) / 10000;
    parent.splitPoints.splice(entry.index, 0, mid);
    return true;
  }

  parent.views[entry.index] = {
    direction,
    views: [group, newGroup],
    splitPoints: [0.5],
  };
  return true;
}
