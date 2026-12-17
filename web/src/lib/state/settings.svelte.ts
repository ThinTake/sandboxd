import { getShellPathSettings, updateShellPathSettings } from '#lib/api.js';
import { formatShellPathDirs, parseShellPathDirs } from '#lib/shellPath.js';

class SettingsState {
  text = $state('');
  savedText = $state('');
  effectivePath = $state('');
  persistent = $state(false);
  loading = $state(false);
  loaded = $state(false);
  saving = $state(false);
  error = $state('');
  saved = $state(false);

  get dirty(): boolean {
    return this.loaded && !this.loading && this.text !== this.savedText;
  }

  async load(): Promise<void> {
    if (this.loading) return;
    this.loading = true;
    this.error = '';
    this.saved = false;
    try {
      const settings = await getShellPathSettings();
      const formatted = formatShellPathDirs(settings.extra_path_dirs ?? []);
      this.text = formatted;
      this.savedText = formatted;
      this.effectivePath = settings.effective_path ?? '';
      this.persistent = settings.persistent === true;
    } catch (err) {
      this.error = err instanceof Error ? err.message : 'Failed to load shell PATH settings.';
    } finally {
      this.loading = false;
      this.loaded = true;
    }
  }

  async save(): Promise<boolean> {
    this.saving = true;
    this.saved = false;
    this.error = '';
    try {
      const settings = await updateShellPathSettings(parseShellPathDirs(this.text));
      const formatted = formatShellPathDirs(settings.extra_path_dirs ?? []);
      this.text = formatted;
      this.savedText = formatted;
      this.effectivePath = settings.effective_path ?? '';
      this.persistent = settings.persistent === true;
      this.saved = true;
      return true;
    } catch (err) {
      this.error = err instanceof Error ? err.message : 'Failed to save shell PATH settings.';
      return false;
    } finally {
      this.saving = false;
    }
  }

  reset() {
    this.text = '';
    this.savedText = '';
    this.effectivePath = '';
    this.persistent = false;
    this.loading = false;
    this.loaded = false;
    this.saving = false;
    this.error = '';
    this.saved = false;
  }
}

export const settings = new SettingsState();
