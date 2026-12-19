// Unit tests for the pure helpers in ./fileKind.ts.
// Run with `npm test` (Node's built-in test runner, type stripping on).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  archiveKind,
  baseName,
  classifyFile,
  collectExpandedPaths,
  extensionOf,
  formatSize,
  initialLoadPlan,
  isMarkdownPath,
  isPathUnderDir,
  languageForPath,
  mimeForPath,
  relativePath,
  retargetPathOnRename,
} from './fileKind.ts';

describe('classifyFile', () => {
  it('classifies text files as editable', () => {
    assert.equal(classifyFile('/workspace/main.py', false), 'edit');
    assert.equal(classifyFile('/workspace/README', false), 'edit');
    assert.equal(classifyFile('/workspace/src/App.svelte', false), 'edit');
  });

  it('previews images regardless of the binary flag', () => {
    assert.equal(classifyFile('/workspace/photo.png', true), 'preview-image');
    assert.equal(classifyFile('/workspace/photo.jpg', true), 'preview-image');
    assert.equal(classifyFile('/workspace/photo.jpeg', true), 'preview-image');
    assert.equal(classifyFile('/workspace/anim.gif', true), 'preview-image');
    assert.equal(classifyFile('/workspace/pic.webp', true), 'preview-image');
    assert.equal(classifyFile('/workspace/pic.bmp', true), 'preview-image');
    assert.equal(classifyFile('/workspace/pic.avif', true), 'preview-image');
    // SVG is text, so the API reports binary=false — it must still preview.
    assert.equal(classifyFile('/workspace/icon.svg', false), 'preview-image');
    assert.equal(classifyFile('/workspace/icon.svg', true), 'preview-image');
  });

  it('previews PDFs and videos regardless of the binary flag', () => {
    assert.equal(classifyFile('/workspace/doc.pdf', true), 'preview-pdf');
    assert.equal(classifyFile('/workspace/doc.pdf', false), 'preview-pdf');
    assert.equal(classifyFile('/workspace/clip.mp4', true), 'preview-video');
    assert.equal(classifyFile('/workspace/clip.webm', true), 'preview-video');
    assert.equal(classifyFile('/workspace/clip.mov', true), 'preview-video');
    assert.equal(classifyFile('/workspace/clip.m4v', true), 'preview-video');
    assert.equal(classifyFile('/workspace/clip.ogg', true), 'preview-video');
  });

  it('previews audio regardless of the binary flag', () => {
    assert.equal(classifyFile('x.wav', true), 'preview-audio');
    assert.equal(classifyFile('x.wav', false), 'preview-audio');
    assert.equal(classifyFile('/workspace/sound.wav', true), 'preview-audio');
    assert.equal(classifyFile('/workspace/song.mp3', true), 'preview-audio');
    assert.equal(classifyFile('/workspace/song.mp3', false), 'preview-audio');
    assert.equal(classifyFile('/workspace/song.m4a', true), 'preview-audio');
    assert.equal(classifyFile('/workspace/song.flac', true), 'preview-audio');
    assert.equal(classifyFile('/workspace/song.opus', true), 'preview-audio');
  });

  it('treats other binaries as info-only', () => {
    assert.equal(classifyFile('/workspace/archive.bin', true), 'info');
    assert.equal(classifyFile('/workspace/archive.zip', true), 'info');
    assert.equal(classifyFile('/workspace/data', true), 'info'); // extension-less
    assert.equal(classifyFile('/workspace/.hidden', true), 'info');
  });

  it('is case-insensitive and handles Windows separators', () => {
    assert.equal(classifyFile('C:\\workspace\\PHOTO.PNG', true), 'preview-image');
    assert.equal(classifyFile('/workspace/Clip.MP4', true), 'preview-video');
    assert.equal(classifyFile('/workspace/notes.PY', false), 'edit');
    // A preview extension on a text-bearing file still previews (order rule 1).
    assert.equal(classifyFile('/workspace/vector.SVG', false), 'preview-image');
  });
});

describe('mimeForPath', () => {
  const cases: Array<[string, string]> = [
    ['/w/doc.pdf', 'application/pdf'],
    ['/w/icon.svg', 'image/svg+xml'],
    ['/w/photo.png', 'image/png'],
    ['/w/photo.jpg', 'image/jpeg'],
    ['/w/photo.jpeg', 'image/jpeg'],
    ['/w/anim.gif', 'image/gif'],
    ['/w/pic.webp', 'image/webp'],
    ['/w/pic.bmp', 'image/bmp'],
    ['/w/pic.avif', 'image/avif'],
    ['/w/clip.mp4', 'video/mp4'],
    ['/w/clip.webm', 'video/webm'],
    ['/w/clip.mov', 'video/quicktime'],
    ['/w/clip.m4v', 'video/x-m4v'],
    ['/w/clip.ogg', 'video/ogg'],
    ['/w/sound.wav', 'audio/wav'],
    ['/w/song.mp3', 'audio/mpeg'],
    ['/w/song.m4a', 'audio/mp4'],
    ['/w/song.flac', 'audio/flac'],
    ['/w/song.opus', 'audio/opus'],
    ['/w/notes.txt', 'application/octet-stream'],
    ['/w/archive.zip', 'application/octet-stream'],
    ['/w/noext', 'application/octet-stream'],
    ['/w/.gitignore', 'application/octet-stream'],
    ['/w/PHOTO.PNG', 'image/png'],
    ['C:\\w\\doc.PDF', 'application/pdf'],
  ];

  for (const [path, expected] of cases) {
    it(`${path} -> ${expected}`, () => {
      assert.equal(mimeForPath(path), expected);
    });
  }
});

describe('initialLoadPlan', () => {
  it('previews media by extension without reading first', () => {
    assert.equal(initialLoadPlan('/w/doc.pdf'), 'preview');
    assert.equal(initialLoadPlan('/w/icon.svg'), 'preview');
    assert.equal(initialLoadPlan('/w/photo.png'), 'preview');
    assert.equal(initialLoadPlan('/w/clip.mp4'), 'preview');
    assert.equal(initialLoadPlan('x.wav'), 'preview');
    assert.equal(initialLoadPlan('/w/song.mp3'), 'preview');
  });

  it('keeps preview precedence even after a 413 status', () => {
    assert.equal(initialLoadPlan('/w/doc.pdf', 413), 'preview');
  });

  it('reads other files first, with info fallback on 413', () => {
    assert.equal(initialLoadPlan('/w/big.txt'), 'read');
    assert.equal(initialLoadPlan('/w/big.txt', 413), 'info-on-413');
    assert.equal(initialLoadPlan('/w/big.txt', 500), 'read');
    assert.equal(initialLoadPlan('/w/big.txt', null), 'read');
  });

  it('reads extension-less files (no preview extension to skip the read)', () => {
    assert.equal(initialLoadPlan('/w/data'), 'read');
    assert.equal(initialLoadPlan('/w/data', 413), 'info-on-413');
  });
});

describe('path rename / containment helpers', () => {
  it('retargets exact and nested paths on rename', () => {
    assert.equal(retargetPathOnRename('/w/foo.txt', '/w/foo.txt', '/w/bar.txt'), '/w/bar.txt');
    assert.equal(retargetPathOnRename('/w/dir/a.txt', '/w/dir', '/w/moved'), '/w/moved/a.txt');
    assert.equal(
      retargetPathOnRename('/w/dir/sub/a.txt', '/w/dir/', '/w/moved'),
      '/w/moved/sub/a.txt',
    );
    assert.equal(
      retargetPathOnRename('C:\\w\\dir\\a.txt', 'C:\\w\\dir', 'C:\\w\\moved'),
      'C:\\w\\moved\\a.txt',
    );
  });

  it('does not retarget siblings sharing a string prefix', () => {
    assert.equal(retargetPathOnRename('/w/foobar.txt', '/w/foo', '/w/moved'), null);
    assert.equal(retargetPathOnRename('/w/other.txt', '/w/dir', '/w/moved'), null);
  });

  it('checks directory containment strictly', () => {
    assert.equal(isPathUnderDir('/w/dir/a.txt', '/w/dir'), true);
    assert.equal(isPathUnderDir('/w/dir/sub/a.txt', '/w/dir/'), true);
    assert.equal(isPathUnderDir('/w/dir', '/w/dir'), false);
    assert.equal(isPathUnderDir('/w/foobar', '/w/foo'), false);
  });

  it('makes paths relative to the workspace root', () => {
    assert.equal(relativePath('/w/src/a.ts', '/w'), 'src/a.ts');
    assert.equal(relativePath('/w/src/a.ts', '/w/'), 'src/a.ts');
    assert.equal(relativePath('C:\\w\\src\\a.ts', 'C:\\w'), 'src\\a.ts');
    assert.equal(relativePath('/other/a.ts', '/w'), null);
    assert.equal(relativePath('/w/a.ts', ''), null);
  });
});

describe('collectExpandedPaths', () => {
  it('collects expanded paths in preorder, parents before children', () => {
    const tree = [
      {
        path: '/w/a',
        expanded: true,
        children: [
          { path: '/w/a/b', expanded: true, children: [{ path: '/w/a/b/c', expanded: false }] },
          { path: '/w/a/d', expanded: false },
        ],
      },
      { path: '/w/e', expanded: false },
      { path: '/w/f', expanded: true },
    ];
    assert.deepEqual(collectExpandedPaths(tree), ['/w/a', '/w/a/b', '/w/f']);
  });

  it('returns nothing for a collapsed or empty tree', () => {
    assert.deepEqual(collectExpandedPaths([]), []);
    assert.deepEqual(collectExpandedPaths([{ path: '/w/a', expanded: false }]), []);
  });
});

describe('languageForPath', () => {
  const cases: Array<[string, string]> = [
    ['/w/a.ts', 'typescript'],
    ['/w/a.tsx', 'typescript'],
    ['/w/a.js', 'javascript'],
    ['/w/a.jsx', 'javascript'],
    ['/w/a.mjs', 'javascript'],
    ['/w/a.cjs', 'javascript'],
    ['/w/a.json', 'json'],
    ['/w/a.yaml', 'yaml'],
    ['/w/a.yml', 'yaml'],
    ['/w/a.md', 'markdown'],
    ['/w/a.html', 'html'],
    ['/w/a.css', 'css'],
    ['/w/a.scss', 'scss'],
    ['/w/a.go', 'go'],
    ['/w/a.py', 'python'],
    ['/w/a.rs', 'rust'],
    ['/w/a.sh', 'shell'],
    ['/w/a.bash', 'shell'],
    ['/w/a.c', 'c'],
    ['/w/a.h', 'c'],
    ['/w/a.cpp', 'cpp'],
    ['/w/a.hpp', 'cpp'],
    ['/w/a.java', 'java'],
    ['/w/a.xml', 'xml'],
    // No TOML grammar ships with Monaco; `ini` (key=value/sections) is used.
    ['/w/a.toml', 'ini'],
    ['/w/a.sql', 'sql'],
    ['/w/Dockerfile', 'plaintext'],
    ['/w/noext', 'plaintext'],
    ['/w/.gitignore', 'plaintext'],
  ];

  for (const [path, expected] of cases) {
    it(`${path} -> ${expected}`, () => {
      assert.equal(languageForPath(path), expected);
    });
  }
});

describe('isMarkdownPath', () => {
  it('recognizes .md and .markdown, case-insensitively', () => {
    assert.equal(isMarkdownPath('/workspace/README.md'), true);
    assert.equal(isMarkdownPath('/workspace/docs/guide.MARKDOWN'), true);
    assert.equal(isMarkdownPath('/workspace/notes.txt'), false);
    assert.equal(isMarkdownPath('/workspace/md'), false);
  });
});

describe('archiveKind', () => {
  it('recognizes extractible archive extensions case-insensitively', () => {
    assert.equal(archiveKind('/workspace/bundle.zip'), 'zip');
    assert.equal(archiveKind('C:\\workspace\\DATA.ZIP'), 'zip');
    assert.equal(archiveKind('/workspace/src.tar'), 'tar');
    assert.equal(archiveKind('/workspace/src.tar.gz'), 'tar.gz');
    assert.equal(archiveKind('/workspace/src.TGZ'), 'tar.gz');
    assert.equal(archiveKind('/workspace/src.tar.bz2'), 'tar.bz2');
    assert.equal(archiveKind('/workspace/src.tbz2'), 'tar.bz2');
  });

  it('ignores non-archives and extensionless names', () => {
    assert.equal(archiveKind('/workspace/notes.txt'), null);
    assert.equal(archiveKind('/workspace/folder.zip/file.txt'), null);
    assert.equal(archiveKind('/workspace/zip'), null);
    assert.equal(archiveKind('/workspace/archive.gz'), null);
  });
});

describe('extensionOf / baseName / formatSize', () => {
  it('extracts extensions', () => {
    assert.equal(extensionOf('/w/a.TAR.GZ'), 'gz');
    assert.equal(extensionOf('C:\\w\\a.py'), 'py');
    assert.equal(extensionOf('/w/.gitignore'), '');
    assert.equal(extensionOf('/w/noext'), '');
    assert.equal(extensionOf('/w/dir.with.dots/file'), '');
  });

  it('extracts basenames', () => {
    assert.equal(baseName('/workspace/src/App.svelte'), 'App.svelte');
    assert.equal(baseName('C:\\workspace\\file.txt'), 'file.txt');
    assert.equal(baseName('file.txt'), 'file.txt');
  });

  it('formats sizes', () => {
    assert.equal(formatSize(0), '0 B');
    assert.equal(formatSize(512), '512 B');
    assert.equal(formatSize(1024), '1.0 KiB');
    assert.equal(formatSize(1536), '1.5 KiB');
    assert.equal(formatSize(1024 * 1024), '1.0 MiB');
    assert.equal(formatSize(-1), '—');
  });
});
