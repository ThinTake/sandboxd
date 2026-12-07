// Pure helpers for the agent shell PATH settings panel
// (ShellPathPanel.svelte). The server is the authority on validation
// (absolute paths, dedupe, limits); these helpers only turn the
// textarea into a clean list and back.

/** Parse textarea content into directories: entries may be separated by
 *  newlines or commas, trimmed, matching surrounding quotes stripped,
 *  blanks and duplicates dropped. */
export function parseShellPathDirs(text: string): string[] {
  const seen = new Set<string>();
  const dirs: string[] = [];
  for (const line of text.split(/[\r\n,]+/)) {
    let entry = line.trim();
    if (entry.length >= 2) {
      const first = entry[0];
      const last = entry[entry.length - 1];
      if (first === last && (first === '"' || first === "'")) {
        entry = entry.slice(1, -1).trim();
      }
    }
    if (entry === '' || seen.has(entry)) continue;
    seen.add(entry);
    dirs.push(entry);
  }
  return dirs;
}

/** Render directories for the textarea, one per line. */
export function formatShellPathDirs(dirs: string[]): string {
  return dirs.join('\n');
}
