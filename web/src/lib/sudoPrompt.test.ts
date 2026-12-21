// Unit tests for the sudo prompt detector. Run with `npm test`.
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { SudoPromptDetector } from './sudoPrompt.ts';

describe('SudoPromptDetector', () => {
  it('detects the Debian sudo prompt', () => {
    const d = new SudoPromptDetector();
    assert.equal(d.feed('[sudo] password for agent: '), true);
  });

  it('detects a prompt split across chunks and ANSI escapes', () => {
    const d = new SudoPromptDetector();
    assert.equal(d.feed('\r\n\x1b[32m[sudo] pass'), false);
    assert.equal(d.feed('word for agent:\x1b[0m '), true);
  });

  it('ignores other password prompts', () => {
    const d = new SudoPromptDetector();
    assert.equal(d.feed('agent@host password: '), false);
    assert.equal(d.feed('\r\nPassword: '), false);
    assert.equal(d.feed('New password: '), false);
  });

  it('does not retrigger on stale prompts', () => {
    const d = new SudoPromptDetector();
    assert.equal(d.feed('[sudo] password for agent: '), true);
    assert.equal(d.feed('\r\nReading package lists...\r\n'), false);
  });

  it('detects a second prompt after a wrong password', () => {
    const d = new SudoPromptDetector();
    assert.equal(d.feed('[sudo] password for agent: '), true);
    assert.equal(d.feed('\r\nSorry, try again.\r\n[sudo] password for agent: '), true);
  });

  it('ignores a prompt that is not at the end of output', () => {
    const d = new SudoPromptDetector();
    assert.equal(d.feed('[sudo] password for agent: \r\nhello'), false);
  });
});
