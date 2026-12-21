// Detects the sudo password prompt at the end of terminal output so the UI can
// offer a passkey-backed fill button. Pure helper (no DOM/xterm dependency),
// unit tested in sudoPrompt.test.ts.

const MAX_TAIL = 512;

// Debian/Ubuntu sudo prints "[sudo] password for agent: " with no trailing
// newline, after turning off echo. Anchor to the end so stale prompts already
// scrolled past do not retrigger on unrelated output.
const SUDO_PROMPT = /\[sudo\]\s+password for [^:\r\n]{1,64}:[ \t]*$/;

// CSI, OSC, and two-byte escape sequences. Incomplete escapes stay in the
// tail and are stripped once the next chunk completes them.
const ANSI_ESCAPE = /\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])/g;

export class SudoPromptDetector {
  private tail = '';

  /** Feed a decoded output chunk; true when it completes a sudo prompt. */
  feed(chunk: string): boolean {
    if (!chunk) return false;
    const cleaned = (this.tail + chunk).replace(ANSI_ESCAPE, '').replace(/\r/g, '');
    this.tail = cleaned.slice(-MAX_TAIL);
    if (!SUDO_PROMPT.test(this.tail)) return false;
    // Clear so the prompt is reported once; a retry prints it again.
    this.tail = '';
    return true;
  }

  reset() {
    this.tail = '';
  }
}
