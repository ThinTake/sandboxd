// Pure link detection for terminal output.
//
// `findLinks` scans a single terminal buffer line and reports clickable
// URLs and file paths in it. `resolveFilePath` turns a detected relative
// path into an absolute one against a terminal session's cwd. Both are
// pure (no DOM, no filesystem) so they can be unit-tested with node:test.
//
// Detection heuristics (deliberately simple and documented):
// - URLs: `http://` / `https://` followed by non-whitespace (excluding
//   `<>"'`). Trailing sentence punctuation (`. , ; : ! ?`) is stripped,
//   as are trailing `)` / `]` / `}` closers that are unmatched within
//   the URL — e.g. `(https://example.com/a)` links the URL only, while
//   `https://en.wikipedia.org/wiki/Foo_(bar)` keeps its balanced parens.
//   Only http(s) URLs are ever reported; other `scheme://...` tokens are
//   masked out of file scanning but never produced as links.
// - Files: POSIX absolute (`/workspace/src/main.go`), `./` / `../`
//   prefixed (`./a/b.py`), Windows drive (`C:\proj\main.go`,
//   `C:/proj/main.go`), separator relative (`src/main.go`, `src\main.go`)
//   and bare filenames (`main.go`). An optional `:line` / `:line:col`
//   suffix after the filename is parsed into numbers and is not part of
//   `rawPath` (it is part of the link's matched `text`/range).
//   Absolute, `./`-prefixed and drive paths are unambiguous, so they are
//   linked with or without an extension. Unprefixed relative paths and
//   bare names require a usable extension (or a dotfile name such as
//   `.gitignore`) in the final segment, so ordinary prose such as
//   `and/or`, version numbers (`1.2.3`) and IP addresses are not linked.
// - URLs win on overlap: URL ranges are masked before file scanning, so
//   `https://host/a/b.txt` is one URL and never also a file path.
//   Returned links are sorted by start offset and never overlap.
//
// Known limitation: detection is per buffer line (xterm link providers
// are per-line), so a URL or path wrapped across terminal lines may not
// be detected as a single link. Paths containing spaces are likewise
// unsupported — whitespace ends a candidate token.
//
// Runtime roles (per the xterm.js link-handling guide): implicit
// http/https URLs in plain output are matched by @xterm/addon-web-links,
// not by this module — the URL cases above remain as detector
// documentation and as the masking/classification logic reused below.
// The custom link provider in TerminalTabs only surfaces `kind: 'file'`
// links from `findLinks`. Explicit OSC 8 hyperlinks and implicit URLs
// both route through `classifyLinkText` + `shouldActivateLink` here.

export interface DetectedLink {
  /** 0-based character offset of the first character, into the line. */
  start: number;
  /** 0-based character offset one past the last character (`[start, end)`). */
  end: number;
  /** The exact matched text: `line.slice(start, end)`. */
  text: string;
  kind: 'url' | 'file';
  /** Files only: the path as written, without any `:line[:col]` suffix. */
  rawPath?: string;
  /** Files only: 1-based line number from a `:line` suffix, when present. */
  line?: number;
  /** Files only: 1-based column number from a `:line:col` suffix, when present. */
  column?: number;
}

const TRAILING_PUNCTUATION = '.,;:!?';

/** Count occurrences of a single character in a slice of the line. */
function countChar(line: string, start: number, end: number, ch: string): number {
  let count = 0;
  for (let i = start; i < end; i++) {
    if (line[i] === ch) count++;
  }
  return count;
}

/**
 * Trim a raw URL match (`http://…` plus whatever followed it) down to the
 * URL itself: strip trailing sentence punctuation, and strip trailing
 * `)`/`]`/`}` closers while they are unmatched inside the match.
 * Returns the exclusive end offset, or -1 when nothing usable remains
 * after the scheme (e.g. a bare `https://.`).
 */
function trimUrlEnd(line: string, matchStart: number, matchEnd: number): number {
  let end = matchEnd;
  while (end > matchStart) {
    const ch = line[end - 1];
    if (TRAILING_PUNCTUATION.includes(ch)) {
      end--;
      continue;
    }
    if (ch === ')' && countChar(line, matchStart, end, '(') < countChar(line, matchStart, end, ')')) {
      end--;
      continue;
    }
    if (ch === ']' && countChar(line, matchStart, end, '[') < countChar(line, matchStart, end, ']')) {
      end--;
      continue;
    }
    if (ch === '}' && countChar(line, matchStart, end, '{') < countChar(line, matchStart, end, '}')) {
      end--;
      continue;
    }
    break;
  }
  const schemeEnd = line.indexOf('://', matchStart);
  if (schemeEnd < 0 || schemeEnd + 3 >= end) return -1;
  // The host part (up to the first path/query/fragment delimiter) must
  // be non-empty — `https:///path` on its own is not a usable URL.
  let hostEnd = end;
  for (const delim of ['/', '?', '#']) {
    const idx = line.indexOf(delim, schemeEnd + 3);
    if (idx >= 0 && idx < hostEnd) hostEnd = idx;
  }
  if (hostEnd <= schemeEnd + 3) return -1;
  return end;
}

// Any `scheme://token` — used to mask URL-like ranges out of file
// scanning. Only http(s) ranges become links (see trimUrlEnd/scheme check).
const SCHEME_TOKEN_PATTERN = /[A-Za-z][A-Za-z0-9+.-]*:\/\/[^\s<>"']+/g;

// A single path segment: ordinary names (optionally dotted, e.g.
// `main.go`, `archive.tar.gz`), dotfiles (`.gitignore`), or a bare
// `.` / `..` segment. The dot rules mean a segment never ends in a dot,
// so a sentence-ending `main.go.` stops before the final period.
const SEGMENT = String.raw`(?:[A-Za-z0-9_~%+\-@]+(?:\.[A-Za-z0-9_~%+\-@]+)*|\.[A-Za-z0-9_~%+\-@]+(?:\.[A-Za-z0-9_~%+\-@]+)*|\.{1,2})`;

// File candidates. Group 1 is the path itself; groups 2/3 are the
// optional `:line` / `:col` suffix. The trailing lookahead keeps a
// suffix from swallowing the leading digits of something like `:12am`
// (the path alone still matches in that case).
// Alternatives, in order: Windows drive absolute, POSIX absolute,
// `./`/`../` prefixed, separator relative, bare filename.
const FILE_PATTERN = new RegExp(
  String.raw`([A-Za-z]:[\\/]${SEGMENT}(?:[\\/]${SEGMENT})*|\/(?:${SEGMENT}[\\/])*${SEGMENT}|(?:\.{1,2}[\\/])+${SEGMENT}(?:[\\/]${SEGMENT})*|${SEGMENT}(?:[\\/]${SEGMENT})+|${SEGMENT})(?::(\d+)(?::(\d+))?)?(?![0-9A-Za-z])`,
  'g',
);

/** Final segment of an OS-style path (`/` or `\` separated). */
function finalSegment(path: string): string {
  const idx = Math.max(path.lastIndexOf('/'), path.lastIndexOf('\\'));
  return idx >= 0 ? path.slice(idx + 1) : path;
}

/**
 * Whether a final segment looks like a file name worth linking on its
 * own merits: a dotfile name (`.gitignore`) or a name whose extension
 * contains at least one letter (`main.go`, `archive.tar.gz`). The
 * letter requirement keeps versions (`1.2.3`) and IPs (`10.0.0.1`) —
 * whose trailing component is all digits — from being linked.
 */
function hasUsableExtension(segment: string): boolean {
  const dot = segment.lastIndexOf('.');
  if (dot < 0) return false;
  if (dot === 0) {
    // Dotfile (`.gitignore`) or a lone `.`/`..` segment. A dotfile with
    // a second dot (`.hidden.txt`) falls through to the extension check.
    if (segment.length <= 1 || segment === '..') return false;
    if (segment.indexOf('.', 1) < 0) return true;
  }
  if (dot === segment.length - 1) return false;
  const ext = segment.slice(dot + 1);
  return /^[A-Za-z0-9]+$/.test(ext) && /[A-Za-z]/.test(ext);
}

/** Whether a matched path candidate qualifies as a file link. */
function isFileCandidate(rawPath: string): boolean {
  // A trailing `.`/`..` segment is a directory reference, not a file
  // (this also keeps patterns like `go test ./...` from being linked).
  const tail = finalSegment(rawPath);
  if (tail === '.' || tail === '..') return false;
  // Windows drive absolute (`C:\…`, `C:/…`) — unambiguous.
  if (/^[A-Za-z]:[\\/]/.test(rawPath)) return true;
  // POSIX absolute (`/…`) — unambiguous.
  if (rawPath.startsWith('/')) return true;
  // Explicitly prefixed (`./…`, `../…`, `.\…`, `..\…`) — unambiguous.
  if (/^\.{1,2}[\\/]/.test(rawPath)) return true;
  // Everything else (separator-relative and bare names) needs a usable
  // extension in the final segment.
  return hasUsableExtension(finalSegment(rawPath));
}

/** Detect all URL and file links in a single terminal line. */
export function findLinks(line: string): DetectedLink[] {
  if (!line) return [];

  const links: DetectedLink[] = [];
  // Masked copy of the line: URL-like ranges blanked to spaces (offsets
  // preserved) so file scanning never sees inside them.
  const masked = line.split('');

  for (const match of line.matchAll(SCHEME_TOKEN_PATTERN)) {
    const start = match.index;
    const end = trimUrlEnd(line, start, start + match[0].length);
    if (end < 0) continue;
    // Mask the whole token, including any trimmed trailing punctuation
    // (that punctuation cannot start a file link anyway, and masking it
    // keeps offsets simple).
    for (let i = start; i < start + match[0].length; i++) masked[i] = ' ';
    if (/^https?:\/\//i.test(line.slice(start, end))) {
      links.push({ start, end, text: line.slice(start, end), kind: 'url' });
    }
  }

  const maskedLine = masked.join('');
  for (const match of maskedLine.matchAll(FILE_PATTERN)) {
    const rawPath = match[1];
    if (!rawPath || !isFileCandidate(rawPath)) continue;
    const start = match.index;
    const end = start + match[0].length;
    const link: DetectedLink = {
      start,
      end,
      text: line.slice(start, end),
      kind: 'file',
      rawPath,
    };
    if (match[2] !== undefined) link.line = Number.parseInt(match[2], 10);
    if (match[3] !== undefined) link.column = Number.parseInt(match[3], 10);
    links.push(link);
  }

  links.sort((a, b) => a.start - b.start || a.end - b.end);
  // Defensive de-overlap: keep the earliest link when ranges collide
  // (masking should already prevent URL/file overlaps).
  const result: DetectedLink[] = [];
  for (const link of links) {
    const prev = result[result.length - 1];
    if (prev && link.start < prev.end) continue;
    result.push(link);
  }
  return result;
}

/**
 * Lexically resolve `rawPath` against a terminal session's `cwd`.
 *
 * Pure string surgery — no filesystem access. Absolute paths (POSIX,
 * Windows drive, or UNC-style leading separators) pass through with
 * `.`/`..` segments normalized; relative paths are joined onto `cwd`
 * (when given) and normalized the same way, preserving leading `..`
 * segments that cannot be resolved against a relative/absent cwd and
 * clamping `..` at a filesystem root. The separator style follows the
 * cwd when it has one, otherwise the path's own. Windows drive-relative
 * paths (`C:main.go`, no separator after the colon) are out of scope;
 * they are normalized segment-wise without inventing a root separator.
 */
export function resolveFilePath(cwd: string, rawPath: string): string {
  if (!rawPath) return cwd || rawPath;

  const isAbsolute = (p: string) =>
    /^[A-Za-z]:[\\/]/.test(p) || p.startsWith('/') || p.startsWith('\\');

  // Effective path to normalize: the path itself when absolute,
  // otherwise cwd joined in front of it ('' cwd leaves it relative).
  const effective =
    isAbsolute(rawPath) || !cwd
      ? rawPath
      : cwd.endsWith('/') || cwd.endsWith('\\')
        ? `${cwd}${rawPath}`
        : `${cwd}/${rawPath}`;

  // Split off a root prefix: a Windows drive (`C:` plus its separator
  // when present), a UNC-style pair of separators, or a single root
  // separator. The prefix is preserved verbatim (case and separator).
  let prefix = '';
  let rest = effective;
  const drive = /^([A-Za-z]:)([\\/]+)?/.exec(effective);
  if (drive) {
    prefix = drive[1] + (drive[2] ? drive[2][0] : '');
    rest = effective.slice(drive[0].length);
  } else if (/^[\\/]{2}/.test(effective)) {
    prefix = effective.slice(0, 2);
    rest = effective.slice(2);
  } else if (/^[\\/]/.test(effective)) {
    prefix = effective.slice(0, 1);
    rest = effective.slice(1);
  }
  const rooted = prefix.length > 0 && /[\\/]/.test(prefix);

  // Separator style: a rooted prefix dictates it; otherwise prefer the
  // cwd's style, then the path's.
  let separator: string;
  if (prefix.includes('\\')) separator = '\\';
  else if (prefix.includes('/')) separator = '/';
  else if (prefix) separator = rawPath.includes('\\') ? '\\' : '/';
  else if (cwd.includes('\\')) separator = '\\';
  else if (!cwd.includes('/') && rawPath.includes('\\')) separator = '\\';
  else separator = '/';

  const segments: string[] = [];
  for (const segment of rest.split(/[\\/]+/)) {
    if (segment === '' || segment === '.') continue;
    if (segment === '..') {
      const top = segments[segments.length - 1];
      if (top !== undefined && top !== '..') {
        segments.pop();
      } else if (!rooted) {
        segments.push('..');
      }
      // Rooted (or drive-rooted): `..` at the root is discarded.
      continue;
    }
    segments.push(segment);
  }

  if (segments.length === 0) {
    if (prefix) return prefix;
    return '.';
  }
  return prefix + segments.join(separator);
}

// --- Link activation policy (xterm link-handling guide) --------------------
//
// Clicking a terminal link must never navigate on a plain click — that
// would hijack ordinary text selection. Following the guide, activation
// requires a modifier: Cmd (`metaKey`) on macOS, Ctrl elsewhere. Only
// allowlisted targets may activate: http/https URLs open in a new tab,
// and `file://` URIs / scheme-less file paths (typically from OSC 8
// hyperlinks) open in the editor after an existence check by the caller.

/** Minimal structural view of a mouse event, for pure/testable checks. */
export interface LinkEventLike {
  metaKey?: boolean;
  ctrlKey?: boolean;
}

/** Whether this app requires a modifier key to activate a terminal link. */
export function linkRequiresModifier(): boolean {
  return true;
}

/** Guide-style macOS detection: `/Mac/` tested against the platform. */
export function isMacPlatform(
  platform: string = typeof navigator !== 'undefined' ? navigator.platform : '',
): boolean {
  return /Mac/.test(platform);
}

/** The modifier name shown in hover hints: `Cmd` on macOS, else `Ctrl`. */
export function requiredModifierName(isMac: boolean): string {
  return isMac ? 'Cmd' : 'Ctrl';
}

/**
 * Whether `event` carries the modifier required by the guide: Cmd on
 * macOS, Ctrl everywhere else. Always true when no modifier is required.
 */
export function hasRequiredModifier(event: LinkEventLike, isMac: boolean): boolean {
  if (!linkRequiresModifier()) return true;
  return isMac ? event.metaKey === true : event.ctrlKey === true;
}

/** Result of classifying raw link text (implicit URL or OSC 8 URI/text). */
export type ClassifiedLink =
  | { kind: 'url'; url: string }
  | { kind: 'file'; rawPath: string; line?: number; column?: number }
  | { kind: 'other' };

/**
 * Convert a `file:` URI to a filesystem path: strip the scheme and an
 * empty/`localhost` authority, drop any query/fragment, URL-decode, and
 * un-prefix a Windows drive (`/C:/…` → `C:/…`). Returns null for other
 * authorities (e.g. `file://server/share`), empty paths, and malformed
 * percent-encoding.
 */
function fileUriToPath(uri: string): string | null {
  let rest = uri.slice('file:'.length);
  const cut = rest.search(/[?#]/);
  if (cut >= 0) rest = rest.slice(0, cut);

  let path: string;
  if (rest.startsWith('//')) {
    const after = rest.slice(2);
    const slash = after.indexOf('/');
    const authority = slash >= 0 ? after.slice(0, slash) : after;
    if (authority !== '' && authority.toLowerCase() !== 'localhost') return null;
    path = slash >= 0 ? after.slice(slash) : '/';
  } else {
    path = rest;
  }
  if (!path) return null;

  try {
    path = decodeURIComponent(path);
  } catch {
    return null;
  }
  if (/^\/[A-Za-z]:\//.test(path) || /^\/[A-Za-z]:$/.test(path)) path = path.slice(1);
  return path;
}

/** Whether a scheme-less candidate looks path-like enough to try as a file. */
function isPathLike(candidate: string): boolean {
  if (!candidate) return false;
  const tail = finalSegment(candidate);
  if (!tail || tail === '.' || tail === '..') return false;
  if (/[\\/]/.test(candidate)) return true;
  return hasUsableExtension(tail);
}

/**
 * Classify raw link text into the only shapes the terminal may act on:
 * http/https URLs, `file:` URIs, and scheme-less file paths (OSC 8 with a
 * relative/absolute path as its URI). Everything else — `javascript:`,
 * `data:`, other schemes, URLs without a host, non-localhost `file://`
 * authorities, plain prose — is `other` and must never activate.
 *
 * Scheme-less candidates first use `findLinks` (a full-line match keeps
 * its parsed `rawPath`/`:line`); as a fallback for explicit OSC 8 links,
 * any path-like text (separator-bearing, or a name with a usable
 * extension) with an optional `:line[:col]` suffix is treated as a file
 * path. The caller still existence-checks before opening anything, so a
 * permissive classification can only ever no-op on a missing file.
 */
export function classifyLinkText(text: string): ClassifiedLink {
  const t = text.trim();
  if (!t || /\s/.test(t)) return { kind: 'other' };

  if (/^https?:\/\//i.test(t)) {
    const afterScheme = t.slice(t.indexOf('://') + 3);
    let hostEnd = afterScheme.length;
    for (const delim of ['/', '?', '#']) {
      const idx = afterScheme.indexOf(delim);
      if (idx >= 0 && idx < hostEnd) hostEnd = idx;
    }
    if (hostEnd <= 0) return { kind: 'other' };
    return { kind: 'url', url: t };
  }

  if (/^file:/i.test(t)) {
    const rawPath = fileUriToPath(t);
    if (!rawPath) return { kind: 'other' };
    return { kind: 'file', rawPath };
  }

  // Any other scheme is rejected outright — never open arbitrary schemes.
  // A single-letter scheme is a Windows drive (`C:/…`, `C:\…`), and a
  // dotted candidate followed by `:digits` is a `name.go:12` line suffix,
  // not a scheme; both fall through to file-path handling.
  const scheme = /^([A-Za-z][A-Za-z0-9+.-]*):/.exec(t)?.[1];
  if (scheme && scheme.length > 1) {
    const rest = t.slice(scheme.length + 1);
    const isLineSuffix = scheme.includes('.') && /^\d+(?::\d+)?$/.test(rest);
    if (!isLineSuffix) return { kind: 'other' };
  }

  const detected = findLinks(t);
  if (detected.length === 1 && detected[0].kind === 'file' && detected[0].text === t) {
    const link: ClassifiedLink = { kind: 'file', rawPath: detected[0].rawPath ?? t };
    if (detected[0].line !== undefined) link.line = detected[0].line;
    if (detected[0].column !== undefined) link.column = detected[0].column;
    return link;
  }

  // Permissive fallback (explicit OSC 8 paths without an extension, e.g.
  // `src/utils`): strip an optional trailing `:line[:col]` and require a
  // path-like remainder.
  let rawPath = t;
  let line: number | undefined;
  let column: number | undefined;
  const suffix = /:(\d+)(?::(\d+))?$/.exec(t);
  if (suffix && suffix.index > 0 && !/^[A-Za-z]$/.test(t.slice(0, suffix.index))) {
    rawPath = t.slice(0, suffix.index);
    line = Number.parseInt(suffix[1], 10);
    if (suffix[2] !== undefined) column = Number.parseInt(suffix[2], 10);
  }
  if (!isPathLike(rawPath)) return { kind: 'other' };
  const fallback: ClassifiedLink = { kind: 'file', rawPath };
  if (line !== undefined) fallback.line = line;
  if (column !== undefined) fallback.column = column;
  return fallback;
}

/**
 * The activation gate shared by every terminal link mechanism: the
 * target must classify as an allowlisted URL/file AND the event must
 * carry the required modifier (Cmd on macOS, Ctrl elsewhere). Without
 * the modifier this is always false, so text selection never navigates.
 */
export function shouldActivateLink(text: string, event: LinkEventLike, isMac: boolean): boolean {
  if (classifyLinkText(text).kind === 'other') return false;
  return hasRequiredModifier(event, isMac);
}

// --- Markdown preview links -------------------------------------------------
//
// Unlike terminal output, a Markdown link is explicit, so any scheme-less
// href is a file candidate (no prose heuristics): the caller existence-
// checks the resolved path before opening it. Query/fragment are dropped.

export type MarkdownHrefTarget =
  | { kind: 'file'; path: string }
  | { kind: 'external' }
  | { kind: 'ignore' };

/** Classify a Markdown `href` against the linking file's directory (`cwd`). */
export function classifyMarkdownHref(href: string, cwd: string): MarkdownHrefTarget {
  const t = href.trim();
  if (!t || t.startsWith('#') || t.startsWith('?')) return { kind: 'ignore' };
  if (t.startsWith('//')) return { kind: 'external' };

  const scheme = /^([A-Za-z][A-Za-z0-9+.-]*):/.exec(t)?.[1];
  // A single-letter scheme is a Windows drive path, not a scheme.
  if (scheme && scheme.length > 1) {
    if (/^file$/i.test(scheme)) {
      const rawPath = fileUriToPath(t);
      return rawPath ? { kind: 'file', path: resolveFilePath(cwd, rawPath) } : { kind: 'ignore' };
    }
    return { kind: 'external' };
  }

  const cut = t.search(/[?#]/);
  let rawPath = cut >= 0 ? t.slice(0, cut) : t;
  if (!rawPath) return { kind: 'ignore' };
  try {
    rawPath = decodeURIComponent(rawPath);
  } catch {
    return { kind: 'ignore' };
  }
  return { kind: 'file', path: resolveFilePath(cwd, rawPath) };
}
