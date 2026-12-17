// Pure helpers for terminal session ordering and tab-neighbour selection.
import type { TerminalInfo } from '../api.ts';

/**
 * Saved order first (ids previously shown in this browser), then any new
 * sessions oldest-first. Sessions missing from the server response are
 * dropped by the caller, not here.
 */
export function sortTerminalInfos(list: readonly TerminalInfo[], order: readonly string[]): TerminalInfo[] {
  const rank = new Map(order.map((id, i) => [id, i] as const));
  return [...list].sort((a, b) => {
    const ra = rank.get(a.id);
    const rb = rank.get(b.id);
    if (ra !== undefined || rb !== undefined) {
      if (ra === undefined) return 1;
      if (rb === undefined) return -1;
      return ra - rb;
    }
    return (a.created_at ?? '').localeCompare(b.created_at ?? '') || a.id.localeCompare(b.id);
  });
}

/**
 * Which terminal tab becomes active after removing `removedId`: the right
 * neighbour, else the left, else the first remaining session, else null.
 */
export function neighbourAfterRemoval(ids: readonly string[], removedId: string): string | null {
  const index = ids.indexOf(removedId);
  const remaining = ids.filter((id) => id !== removedId);
  if (remaining.length === 0) return null;
  if (index < 0) return remaining[0] ?? null;
  return remaining[index] ?? remaining[index - 1] ?? remaining[0] ?? null;
}
