let counter = 0;

/** Internal-only identifier; not security-sensitive, works outside secure contexts. */
export function newId(prefix: string): string {
  counter += 1;
  return `${prefix}-${Date.now().toString(36)}-${counter.toString(36)}`;
}
