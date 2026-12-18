// Unit tests for the pure helpers in ./links.ts.
// Run with `npm test` (Node's built-in test runner, type stripping on).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  classifyLinkText,
  classifyMarkdownHref,
  findLinks,
  hasRequiredModifier,
  isMacPlatform,
  linkRequiresModifier,
  requiredModifierName,
  resolveFilePath,
  shouldActivateLink,
} from './links.ts';

describe('findLinks: URLs', () => {
  it('detects a plain https URL and excludes a trailing period', () => {
    const line = 'see https://example.com/path.';
    const links = findLinks(line);
    assert.equal(links.length, 1);
    assert.equal(links[0].kind, 'url');
    assert.equal(links[0].text, 'https://example.com/path');
    assert.equal(line.slice(links[0].start, links[0].end), links[0].text);
  });

  it('strips other trailing sentence punctuation', () => {
    for (const line of [
      'go https://example.com/a, then rest',
      'go https://example.com/a; then rest',
      'go https://example.com/a: then rest',
      'wow https://example.com/a!',
      'really https://example.com/a?',
    ]) {
      const links = findLinks(line);
      assert.equal(links.length, 1, line);
      assert.equal(links[0].text, 'https://example.com/a', line);
    }
  });

  it('strips an unmatched trailing closing bracket but keeps balanced parens', () => {
    const wrapped = findLinks('(https://example.com/a)');
    assert.equal(wrapped.length, 1);
    assert.equal(wrapped[0].text, 'https://example.com/a');

    const balanced = findLinks('https://en.wikipedia.org/wiki/Foo_(bar)');
    assert.equal(balanced.length, 1);
    assert.equal(balanced[0].text, 'https://en.wikipedia.org/wiki/Foo_(bar)');
  });

  it('does not also match a URL with path/query as a file', () => {
    const links = findLinks('go https://example.com/a/b.txt?q=src/main.go:1 now');
    assert.equal(links.length, 1);
    assert.equal(links[0].kind, 'url');
    assert.equal(links[0].text, 'https://example.com/a/b.txt?q=src/main.go:1');
  });

  it('keeps a URL containing a .txt suffix a URL, never a file', () => {
    const links = findLinks('open https://host/a/b.txt please');
    assert.equal(links.length, 1);
    assert.equal(links[0].kind, 'url');
    assert.equal(links[0].text, 'https://host/a/b.txt');
  });

  it('never produces non-http(s) schemes as URL links', () => {
    assert.deepEqual(findLinks('file at ftp://example.com/a.txt here'), []);
    assert.deepEqual(findLinks('file at javascript://alert(1) here'), []);
  });

  it('detects http (not only https) URLs', () => {
    const links = findLinks('http://localhost:8080/ui/ is up');
    assert.equal(links.length, 1);
    assert.equal(links[0].text, 'http://localhost:8080/ui/');
  });
});

describe('findLinks: file paths', () => {
  it('detects an absolute POSIX path with :line:col', () => {
    const line = 'error at /workspace/src/main.go:42:7: boom';
    const links = findLinks(line);
    assert.equal(links.length, 1);
    assert.equal(links[0].kind, 'file');
    assert.equal(links[0].rawPath, '/workspace/src/main.go');
    assert.equal(links[0].line, 42);
    assert.equal(links[0].column, 7);
    // The suffix is part of the matched text/range, not of rawPath.
    assert.equal(links[0].text, '/workspace/src/main.go:42:7');
    assert.equal(line.slice(links[0].start, links[0].end), links[0].text);
  });

  it('detects a relative path with :line', () => {
    const links = findLinks('see src/main.go:12 for details');
    assert.equal(links.length, 1);
    assert.equal(links[0].rawPath, 'src/main.go');
    assert.equal(links[0].line, 12);
    assert.equal(links[0].column, undefined);
  });

  it('detects a bare filename', () => {
    const links = findLinks('open main.go please');
    assert.equal(links.length, 1);
    assert.equal(links[0].kind, 'file');
    assert.equal(links[0].rawPath, 'main.go');
    assert.equal(links[0].line, undefined);
  });

  it('detects a bare filename with :line:col', () => {
    const links = findLinks('main.go:27:3: something broke');
    assert.equal(links.length, 1);
    assert.equal(links[0].rawPath, 'main.go');
    assert.equal(links[0].line, 27);
    assert.equal(links[0].column, 3);
  });

  it('detects ./ and ../ prefixed paths', () => {
    const dot = findLinks('run ./x.py now');
    assert.equal(dot.length, 1);
    assert.equal(dot[0].rawPath, './x.py');

    const dotdot = findLinks('run ../shared/y.go now');
    assert.equal(dotdot.length, 1);
    assert.equal(dotdot[0].rawPath, '../shared/y.go');
  });

  it('detects Windows drive paths with backslashes and :line', () => {
    const links = findLinks('err C:\\proj\\main.go:3: bad');
    assert.equal(links.length, 1);
    assert.equal(links[0].kind, 'file');
    assert.equal(links[0].rawPath, 'C:\\proj\\main.go');
    assert.equal(links[0].line, 3);
  });

  it('detects Windows drive paths with forward slashes', () => {
    const links = findLinks('err C:/proj/main.go:3 bad');
    assert.equal(links.length, 1);
    assert.equal(links[0].rawPath, 'C:/proj/main.go');
    assert.equal(links[0].line, 3);
  });

  it('detects Windows-style relative paths with backslashes', () => {
    const links = findLinks('err src\\main.go:9 bad');
    assert.equal(links.length, 1);
    assert.equal(links[0].rawPath, 'src\\main.go');
    assert.equal(links[0].line, 9);
  });

  it('excludes trailing sentence punctuation from a file path', () => {
    const links = findLinks('open src/main.go.');
    assert.equal(links.length, 1);
    assert.equal(links[0].rawPath, 'src/main.go');
    assert.equal(links[0].text, 'src/main.go');
  });

  it('detects paths wrapped in brackets or quotes without including them', () => {
    for (const line of ['(src/main.go)', '"src/main.go"', "'src/main.go'"]) {
      const links = findLinks(line);
      assert.equal(links.length, 1, line);
      assert.equal(links[0].rawPath, 'src/main.go', line);
    }
  });

  it('finds no link in plain prose without a path or extension', () => {
    assert.deepEqual(findLinks('hello world, this is fine today'), []);
    assert.deepEqual(findLinks('yes and/or maybe later'), []);
    assert.deepEqual(findLinks('run: go test ./... now'), []);
    assert.deepEqual(findLinks(''), []);
  });

  it('does not link version numbers, IP addresses or times', () => {
    assert.deepEqual(findLinks('version 1.2.3 at 192.168.0.1, time 12:30'), []);
  });

  it('requires an extension for unprefixed relative paths (no prose false positives)', () => {
    // Documented heuristic: absolute and ./-prefixed paths are linked
    // without an extension, unprefixed relative ones are not.
    assert.deepEqual(findLinks('look in src/utils today'), []);
    const abs = findLinks('look in /workspace/src today');
    assert.equal(abs.length, 1);
    assert.equal(abs[0].rawPath, '/workspace/src');
    const prefixed = findLinks('look in ./src today');
    assert.equal(prefixed.length, 1);
    assert.equal(prefixed[0].rawPath, './src');
  });
});

describe('findLinks: multiple links on one line', () => {
  it('returns links in order, non-overlapping, with exact slices', () => {
    const line = 'see src/main.go:12 and https://example.com/x.txt plus main.py';
    const links = findLinks(line);
    assert.equal(links.length, 3);
    assert.deepEqual(
      links.map((l) => l.kind),
      ['file', 'url', 'file'],
    );
    assert.deepEqual(
      links.map((l) => l.text),
      ['src/main.go:12', 'https://example.com/x.txt', 'main.py'],
    );
    for (let i = 0; i < links.length; i++) {
      assert.equal(line.slice(links[i].start, links[i].end), links[i].text);
      if (i > 0) assert.ok(links[i].start >= links[i - 1].end);
    }
    assert.equal(links[0].rawPath, 'src/main.go');
    assert.equal(links[0].line, 12);
  });
});

describe('resolveFilePath', () => {
  it('joins a relative path onto the cwd', () => {
    assert.equal(resolveFilePath('/workspace', 'src/main.go'), '/workspace/src/main.go');
    assert.equal(resolveFilePath('/workspace', 'main.go'), '/workspace/main.go');
  });

  it('resolves ./x.py against the cwd', () => {
    assert.equal(resolveFilePath('/workspace/src', './x.py'), '/workspace/src/x.py');
  });

  it('resolves ../shared/y.go against the cwd', () => {
    assert.equal(resolveFilePath('/workspace/src', '../shared/y.go'), '/workspace/shared/y.go');
  });

  it('normalizes .. segments lexically', () => {
    assert.equal(resolveFilePath('/workspace/a/b', '../../c.go'), '/workspace/c.go');
    assert.equal(resolveFilePath('/workspace', './a/./b/../c.py'), '/workspace/a/c.py');
    // .. at the filesystem root is clamped, never escaping above `/`.
    assert.equal(resolveFilePath('/workspace', '../../../etc/x.go'), '/etc/x.go');
  });

  it('passes absolute POSIX paths through (normalizing . and ..)', () => {
    assert.equal(resolveFilePath('/workspace', '/etc/hosts'), '/etc/hosts');
    assert.equal(resolveFilePath('/workspace', '/a/b/../c.go'), '/a/c.go');
  });

  it('preserves Windows drive paths and backslash style from a Windows cwd', () => {
    assert.equal(resolveFilePath('C:\\proj', 'C:\\other\\main.go'), 'C:\\other\\main.go');
    assert.equal(
      resolveFilePath('C:\\proj\\src', '..\\shared\\y.go'),
      'C:\\proj\\shared\\y.go',
    );
    assert.equal(resolveFilePath('C:\\proj', 'src\\main.go'), 'C:\\proj\\src\\main.go');
  });

  it('preserves forward-slash style for a forward-slash Windows cwd', () => {
    assert.equal(resolveFilePath('C:/proj', 'src/main.go'), 'C:/proj/src/main.go');
    assert.equal(resolveFilePath('C:/proj', 'C:/other/main.go'), 'C:/other/main.go');
  });

  it('keeps leading .. when there is no absolute cwd to resolve against', () => {
    assert.equal(resolveFilePath('', '../x.go'), '../x.go');
    assert.equal(resolveFilePath('', 'src/main.go'), 'src/main.go');
  });

  it('handles a root cwd without duplicating the separator', () => {
    assert.equal(resolveFilePath('/', 'main.go'), '/main.go');
    assert.equal(resolveFilePath('/workspace/', 'main.go'), '/workspace/main.go');
  });
});

describe('link activation policy (modifier + allowlist)', () => {
  it('detects macOS platforms and names the required modifier', () => {
    assert.equal(isMacPlatform('MacIntel'), true);
    assert.equal(isMacPlatform('MacARM64'), true);
    assert.equal(isMacPlatform('Win32'), false);
    assert.equal(isMacPlatform('Linux x86_64'), false);
    assert.equal(requiredModifierName(true), 'Cmd');
    assert.equal(requiredModifierName(false), 'Ctrl');
    assert.equal(linkRequiresModifier(), true);
  });

  it('requires Cmd on macOS and Ctrl elsewhere', () => {
    assert.equal(hasRequiredModifier({ metaKey: true }, true), true);
    assert.equal(hasRequiredModifier({ ctrlKey: true }, true), false);
    assert.equal(hasRequiredModifier({}, true), false);
    assert.equal(hasRequiredModifier({ ctrlKey: true }, false), true);
    assert.equal(hasRequiredModifier({ metaKey: true }, false), false);
    assert.equal(hasRequiredModifier({}, false), false);
  });

  it('shouldActivateLink: modifier matrix for allowlisted targets', () => {
    const cases: Array<[string, boolean, boolean, boolean]> = [
      // [text, isMac, eventHasRequiredModifier, expected]
      ['https://example.com/a', true, true, true],
      ['https://example.com/a', false, true, true],
      ['http://localhost:8080/ui/', false, true, true],
      ['file:///workspace/src/main.go', false, true, true],
      ['file:///workspace/src/main.go', true, true, true],
      ['src/main.go', false, true, true],
      ['src/main.go:12', false, true, true],
      ['/workspace/src/main.go', true, true, true],
    ];
    for (const [text, isMac, withModifier, expected] of cases) {
      const event = isMac ? { metaKey: withModifier } : { ctrlKey: withModifier };
      assert.equal(shouldActivateLink(text, event, isMac), expected, text);
    }
    // No modifier (or the wrong modifier for the platform) never activates.
    for (const text of ['https://example.com/a', 'file:///workspace/src/main.go', 'src/main.go']) {
      assert.equal(shouldActivateLink(text, {}, false), false, text);
      assert.equal(shouldActivateLink(text, {}, true), false, text);
      assert.equal(shouldActivateLink(text, { metaKey: true }, false), false, text);
      assert.equal(shouldActivateLink(text, { ctrlKey: true }, true), false, text);
    }
  });

  it('shouldActivateLink: dangerous/unknown schemes never activate, even with the modifier', () => {
    const ctrl = { ctrlKey: true };
    for (const text of [
      'javascript:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      'ftp://example.com/a.txt',
      'mailto:someone@example.com',
      'vbscript:msgbox(1)',
      'https:///no-host',
      'file://server/share/main.go',
      'hello world',
      '',
    ]) {
      assert.equal(shouldActivateLink(text, ctrl, false), false, text);
      assert.equal(classifyLinkText(text).kind, 'other', text);
    }
  });
});

describe('classifyLinkText', () => {
  it('classifies http/https URLs', () => {
    assert.deepEqual(classifyLinkText('https://example.com/a?b=1'), {
      kind: 'url',
      url: 'https://example.com/a?b=1',
    });
    assert.deepEqual(classifyLinkText('http://localhost:8080/ui/'), {
      kind: 'url',
      url: 'http://localhost:8080/ui/',
    });
  });

  it('strips file:// scheme and empty/localhost authority, and URL-decodes', () => {
    assert.deepEqual(classifyLinkText('file:///workspace/src/main.go'), {
      kind: 'file',
      rawPath: '/workspace/src/main.go',
    });
    assert.deepEqual(classifyLinkText('file://localhost/workspace/src/main.go'), {
      kind: 'file',
      rawPath: '/workspace/src/main.go',
    });
    assert.deepEqual(classifyLinkText('file:///workspace/my%20file.txt'), {
      kind: 'file',
      rawPath: '/workspace/my file.txt',
    });
    assert.deepEqual(classifyLinkText('file:///C:/proj/main.go'), {
      kind: 'file',
      rawPath: 'C:/proj/main.go',
    });
  });

  it('classifies scheme-less file paths, keeping :line:col', () => {
    assert.deepEqual(classifyLinkText('src/main.go:12:3'), {
      kind: 'file',
      rawPath: 'src/main.go',
      line: 12,
      column: 3,
    });
    assert.deepEqual(classifyLinkText('main.go:12'), {
      kind: 'file',
      rawPath: 'main.go',
      line: 12,
    });
    assert.deepEqual(classifyLinkText('/workspace/src/main.go'), {
      kind: 'file',
      rawPath: '/workspace/src/main.go',
    });
    assert.deepEqual(classifyLinkText('C:\\proj\\main.go:3'), {
      kind: 'file',
      rawPath: 'C:\\proj\\main.go',
      line: 3,
    });
    // Explicit OSC 8 relative path without an extension (separator-bearing).
    assert.deepEqual(classifyLinkText('src/utils'), { kind: 'file', rawPath: 'src/utils' });
    assert.deepEqual(classifyLinkText('../shared/y.go'), {
      kind: 'file',
      rawPath: '../shared/y.go',
    });
  });

  it('rejects prose and bare extension-less names as other', () => {
    assert.equal(classifyLinkText('Makefile').kind, 'other');
    assert.equal(classifyLinkText('hello').kind, 'other');
    assert.equal(classifyLinkText('../../').kind, 'other');
  });
});

describe('classifyMarkdownHref', () => {
  const cwd = '/workspace/docs';

  it('resolves relative and absolute file hrefs against the linking file', () => {
    assert.deepEqual(classifyMarkdownHref('./other.md', cwd), {
      kind: 'file',
      path: '/workspace/docs/other.md',
    });
    assert.deepEqual(classifyMarkdownHref('../src/main.go', cwd), {
      kind: 'file',
      path: '/workspace/src/main.go',
    });
    assert.deepEqual(classifyMarkdownHref('/workspace/Makefile', cwd), {
      kind: 'file',
      path: '/workspace/Makefile',
    });
    assert.deepEqual(classifyMarkdownHref('my%20file.txt', cwd), {
      kind: 'file',
      path: '/workspace/docs/my file.txt',
    });
    assert.deepEqual(classifyMarkdownHref('file:///workspace/src/main.go', cwd), {
      kind: 'file',
      path: '/workspace/src/main.go',
    });
  });

  it('drops query and fragment', () => {
    assert.deepEqual(classifyMarkdownHref('other.md?x=1#Heading', cwd), {
      kind: 'file',
      path: '/workspace/docs/other.md',
    });
  });

  it('leaves external, protocol-relative and in-page hrefs alone', () => {
    for (const href of [
      'https://example.com/a',
      'http://localhost:8080/ui/',
      'mailto:someone@example.com',
      '//example.com/a',
      '#heading',
      '?query=1',
      '',
    ]) {
      assert.notEqual(classifyMarkdownHref(href, cwd).kind, 'file', href);
    }
    assert.deepEqual(classifyMarkdownHref('#heading', cwd), { kind: 'ignore' });
    assert.deepEqual(classifyMarkdownHref('https://example.com/a', cwd), { kind: 'external' });
  });
});
