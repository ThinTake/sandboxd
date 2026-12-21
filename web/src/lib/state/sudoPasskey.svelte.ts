import {
  hasSavedSudoPasskey,
  removeSavedSudoPasskey,
  saveSudoPassword,
  unlockSudoPassword,
} from '#lib/sudoPasskey.js';

class SudoPasskeyState {
  configured = $state(hasSavedSudoPasskey());
  saving = $state(false);
  error = $state('');

  async save(password: string): Promise<boolean> {
    if (this.saving) return false;
    this.saving = true;
    this.error = '';
    try {
      await saveSudoPassword(password);
      this.configured = true;
      return true;
    } catch (err) {
      this.error = err instanceof Error ? err.message : String(err);
      return false;
    } finally {
      this.saving = false;
    }
  }

  remove(): void {
    removeSavedSudoPasskey();
    this.configured = hasSavedSudoPasskey();
    this.error = '';
  }

  unlock(): Promise<string> {
    return unlockSudoPassword();
  }
}

export const sudoPasskey = new SudoPasskeyState();
