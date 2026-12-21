// Unit tests for the pure helpers in ./gitFileState.ts.
// Run with `npm test` (Node's built-in test runner, type stripping on).

import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type { GitStatus } from './api.ts';
import {
  buildGitTreeState,
  EMPTY_GIT_DECORATION,
  gitDecorationFor,
} from './gitFileState.ts';

function status(overrides: Partial<GitStatus> = {}): GitStatus {
  return {
    is_repo: true,
    branch: 'main',
    oid: 'abc123',
    upstream: '',
    ahead: 0,
    behind: 0,
    files: [],
    ignored: [],
    submodules: [],
    ...overrides,
  };
}

function change(staged: boolean, unstaged: boolean) {
  return {
    path: '',
    index_status: staged ? 'M' : '.',
    worktree_status: unstaged ? 'M' : '.',
    staged,
    unstaged,
  };
}

describe('buildGitTreeState', () => {
  it('returns empty state for missing or non-repo status', () => {
    for (const value of [null, undefined, status({ is_repo: false })]) {
      const state = buildGitTreeState(value);
      assert.equal(state.changes.size, 0);
      assert.equal(state.ignored.size, 0);
      assert.equal(state.submodules.size, 0);
    }
  });

  it('aggregates file changes onto ancestor directories', () => {
    const state = buildGitTreeState(
      status({
        files: [
          { ...change(false, true), path: 'src/app.ts' },
          { ...change(true, false), path: 'src/lib/util.ts' },
          { ...change(true, true), path: 'both.ts' },
        ],
      }),
    );
    assert.deepEqual(gitDecorationFor(state, 'src/app.ts'), {
      ignored: false,
      submodule: false,
      change: 'unstaged',
    });
    assert.deepEqual(gitDecorationFor(state, 'src/lib/util.ts'), {
      ignored: false,
      submodule: false,
      change: 'staged',
    });
    assert.equal(gitDecorationFor(state, 'src')?.change, 'unstaged');
    assert.equal(gitDecorationFor(state, 'src/lib')?.change, 'staged');
    // Unstaged changes win when both are present.
    assert.equal(gitDecorationFor(state, 'both.ts')?.change, 'unstaged');
    assert.deepEqual(gitDecorationFor(state, 'other.ts'), EMPTY_GIT_DECORATION);
  });

  it('marks ignored files, ignored directories, and their descendants', () => {
    const state = buildGitTreeState(
      status({
        ignored: ['secret.env', 'build/', 'nested\\generated'],
      }),
    );
    assert.equal(gitDecorationFor(state, 'secret.env')?.ignored, true);
    assert.equal(gitDecorationFor(state, 'build')?.ignored, true);
    assert.equal(gitDecorationFor(state, 'build/out/app.js')?.ignored, true);
    assert.equal(gitDecorationFor(state, 'nested/generated/code.js')?.ignored, true);
    assert.equal(gitDecorationFor(state, 'build-tools')?.ignored, false);
    assert.equal(gitDecorationFor(state, 'secret.env.example')?.ignored, false);
  });

  it('marks only the submodule entry itself, not unrelated folders', () => {
    const state = buildGitTreeState(
      status({
        files: [{ ...change(false, true), path: 'libs/mod/src/a.ts' }],
        submodules: ['libs/mod'],
      }),
    );
    assert.equal(gitDecorationFor(state, 'libs/mod')?.submodule, true);
    assert.equal(gitDecorationFor(state, 'libs/mod/src/a.ts')?.submodule, false);
    assert.equal(gitDecorationFor(state, 'libs')?.submodule, false);
    // A dirty submodule still colours its containing folder.
    assert.equal(gitDecorationFor(state, 'libs')?.change, 'unstaged');
  });

  it('drops decoration for paths escaping the workspace', () => {
    const state = buildGitTreeState(
      status({ files: [{ ...change(false, true), path: '../outside.txt' }] }),
    );
    assert.deepEqual(gitDecorationFor(state, '../outside.txt'), EMPTY_GIT_DECORATION);
    assert.deepEqual(gitDecorationFor(state, null), EMPTY_GIT_DECORATION);
    assert.deepEqual(gitDecorationFor(state, ''), EMPTY_GIT_DECORATION);
  });
});
