// Pure helpers for FileManager multi-selection, rubber-band drag
// selection, and clipboard path checks. Kept free of DOM/Svelte so the
// semantics are unit-testable with `node --test` (see selection.test.ts).

export interface SelectionInput {
  /** Flattened visible row paths, in display order. */
  visiblePaths: readonly string[];
  /** Current selection. */
  selected: ReadonlySet<string>;
  /** Anchor path from the last plain/ctrl click, or null. */
  anchor: string | null;
  /** Path of the clicked row. */
  clicked: string;
  /** Ctrl (Windows/Linux) or Cmd (macOS) held. */
  ctrlOrMeta?: boolean;
  /** Shift held. */
  shiftKey?: boolean;
}

export interface SelectionResult {
  selected: Set<string>;
  anchor: string | null;
  /**
   * Whether the caller should also activate the clicked row (today's
   * plain-click behaviour: dirs toggle-expand + become currentDir,
   * files open in the editor). Ctrl/Cmd and Shift clicks never
   * activate — except Shift with no usable anchor, which falls back
   * to plain-click behaviour including activation (see below).
   */
  activate: boolean;
}

/**
 * Compute the selection after a row click:
 * - Plain click: selection = {clicked}, anchor = clicked, activate.
 * - Ctrl/Cmd+click: toggle clicked in the selection, anchor = clicked,
 *   no activation.
 * - Shift+click: selection = the inclusive visible-row range from the
 *   anchor to clicked (either direction), anchor unchanged, no
 *   activation. With Ctrl/Cmd also held the range is unioned with the
 *   prior selection instead of replacing it.
 * - Shift+click with no anchor (or an anchor no longer visible):
 *   falls back to plain-click behaviour, including activation.
 * - Clicked path not in the visible list: no-op (selection and anchor
 *   preserved, no activation) — row clicks are always visible in
 *   practice; this guards programmatic callers.
 */
export function nextSelection(input: SelectionInput): SelectionResult {
  const { visiblePaths, selected, anchor, clicked } = input;
  const clickedIndex = visiblePaths.indexOf(clicked);
  if (clickedIndex < 0) {
    return { selected: new Set(selected), anchor, activate: false };
  }

  const anchorIndex = anchor === null ? -1 : visiblePaths.indexOf(anchor);
  if (input.shiftKey && anchorIndex >= 0) {
    const [lo, hi] =
      anchorIndex <= clickedIndex ? [anchorIndex, clickedIndex] : [clickedIndex, anchorIndex];
    const range = visiblePaths.slice(lo, hi + 1);
    const next = input.ctrlOrMeta ? new Set(selected) : new Set<string>();
    for (const path of range) next.add(path);
    return { selected: next, anchor, activate: false };
  }

  if (input.shiftKey) {
    // No usable anchor: documented fallback to plain click.
    return { selected: new Set([clicked]), anchor: clicked, activate: true };
  }

  if (input.ctrlOrMeta) {
    const next = new Set(selected);
    if (next.has(clicked)) {
      next.delete(clicked);
    } else {
      next.add(clicked);
    }
    return { selected: next, anchor: clicked, activate: false };
  }

  return { selected: new Set([clicked]), anchor: clicked, activate: true };
}

export interface RectLike {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

export interface RowRect {
  path: string;
  rect: RectLike;
}

/** Normalise two opposite corners into a {left,top,right,bottom} rect. */
export function normalizeRect(x1: number, y1: number, x2: number, y2: number): RectLike {
  return {
    left: Math.min(x1, x2),
    top: Math.min(y1, y2),
    right: Math.max(x1, x2),
    bottom: Math.max(y1, y2),
  };
}

/** True when the rects overlap with positive area (touching edges do not count). */
export function rectsIntersect(a: RectLike, b: RectLike): boolean {
  return a.left < b.right && a.right > b.left && a.top < b.bottom && a.bottom > b.top;
}

/** Paths whose row rect intersects the rubber-band rect, in input order. */
export function pathsIntersectingBand(band: RectLike, rows: readonly RowRect[]): string[] {
  const out: string[] = [];
  for (const row of rows) {
    if (rectsIntersect(band, row.rect)) out.push(row.path);
  }
  return out;
}

/** Normalise a path for prefix comparisons: forward slashes, no trailing slash. */
function normalizeForCompare(path: string): string {
  const slashed = path.replace(/\\/g, '/');
  const trimmed = slashed.length > 1 ? slashed.replace(/\/+$/, '') : slashed;
  // Windows drive paths are case-insensitive; POSIX paths are not.
  return /^[A-Za-z]:\//.test(trimmed) ? trimmed.toLowerCase() : trimmed;
}

/**
 * True when `candidate` is `path` itself or lives inside it, comparing
 * on whole path segments (so /a/b is not inside /a/bc). Used to skip
 * pasting a directory into itself/descendant (the backend enforces too).
 */
export function isSameOrDescendantPath(path: string, candidate: string): boolean {
  const parent = normalizeForCompare(path);
  const child = normalizeForCompare(candidate);
  if (parent === child) return true;
  const prefix = parent.endsWith('/') ? parent : `${parent}/`;
  return child.startsWith(prefix);
}

/** Final component of an OS-style path (`/a/b/c.txt` → `c.txt`). */
export function baseNamePath(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, '');
  const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  return idx >= 0 ? trimmed.slice(idx + 1) : trimmed;
}
