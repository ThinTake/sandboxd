// Display helpers for the toolchain installer section in Settings.

/**
 * Turns a raw install-log tail into display lines. curl's --progress-bar
 * updates with carriage returns, so split on \r as well as \n and keep only
 * the last `max` non-trailing lines.
 */
export function logLines(tail: string, max = 200): string[] {
  if (!tail) return [];
  const lines = tail.split(/\r\n|\r|\n/);
  while (lines.length > 0 && lines[lines.length - 1] === '') lines.pop();
  return lines.slice(-max);
}

export const TOOLCHAIN_LABELS: Record<string, string> = {
  go: 'Go',
  node: 'Node.js',
  rust: 'Rust',
  bun: 'Bun',
};

export function toolchainLabel(name: string): string {
  return TOOLCHAIN_LABELS[name] ?? name;
}
