// Display helpers for the Processes sidebar tab (GET /api/v1/processes).

export type ProcessSource = 'terminal' | 'mcp-shell' | 'mcp' | 'sandboxd' | 'system' | string;

const SOURCE_LABELS: Record<string, string> = {
  terminal: 'Terminal',
  'mcp-shell': 'MCP shell',
  mcp: 'MCP',
  sandboxd: 'sandboxd',
  system: 'System',
};

export function sourceLabel(source: string): string {
  return SOURCE_LABELS[source] ?? (source || 'System');
}

/** Badge variant per source; terminal/MCP stand out, the rest stay quiet. */
export function sourceVariant(
  source: string,
): 'default' | 'secondary' | 'outline' {
  if (source === 'terminal') return 'secondary';
  if (source === 'mcp-shell' || source === 'mcp') return 'default';
  return 'outline';
}

export function formatUptime(secs: number): string {
  if (!Number.isFinite(secs) || secs < 0) return '-';
  const s = Math.floor(secs);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, '0')}s`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function formatRSS(kib: number): string {
  if (!Number.isFinite(kib) || kib < 0) return '-';
  if (kib < 1024) return `${Math.round(kib)} KiB`;
  return `${(kib / 1024).toFixed(1)} MiB`;
}
