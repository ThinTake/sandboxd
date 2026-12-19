import {
  getWebPreferences,
  updateWebPreferences,
  type MarkdownOpenMode,
  type WebPreferences,
} from '#lib/api.js';

class PreferencesState {
  wordWrap = $state(false);
  markdownOpenMode = $state<MarkdownOpenMode>('edit');
  persistent = $state(false);
  loading = $state(false);
  loaded = $state(false);
  saving = $state(false);
  error = $state('');
  #inflight: Promise<void> | null = null;

  #apply(prefs: WebPreferences) {
    this.wordWrap = prefs.word_wrap === true;
    this.markdownOpenMode = prefs.markdown_open_mode === 'preview' ? 'preview' : 'edit';
    this.persistent = prefs.persistent === true;
  }

  async load(): Promise<void> {
    if (this.#inflight) return this.#inflight;
    if (this.loaded) return;
    this.loading = true;
    this.error = '';
    this.#inflight = (async () => {
      try {
        this.#apply(await getWebPreferences());
        this.loaded = true;
      } catch (err) {
        this.error = err instanceof Error ? err.message : 'Failed to load preferences.';
      } finally {
        this.loading = false;
        this.#inflight = null;
      }
    })();
    return this.#inflight;
  }

  async #update(wordWrap: boolean, markdownOpenMode: MarkdownOpenMode): Promise<boolean> {
    if (this.saving) return false;
    const prev = { wordWrap: this.wordWrap, markdownOpenMode: this.markdownOpenMode };
    this.wordWrap = wordWrap;
    this.markdownOpenMode = markdownOpenMode;
    this.saving = true;
    this.error = '';
    try {
      this.#apply(
        await updateWebPreferences({
          word_wrap: wordWrap,
          markdown_open_mode: markdownOpenMode,
        }),
      );
      this.loaded = true;
      return true;
    } catch (err) {
      this.wordWrap = prev.wordWrap;
      this.markdownOpenMode = prev.markdownOpenMode;
      this.error = err instanceof Error ? err.message : 'Failed to save preferences.';
      return false;
    } finally {
      this.saving = false;
    }
  }

  setWordWrap(value: boolean): Promise<boolean> {
    return this.#update(value, this.markdownOpenMode);
  }

  setMarkdownOpenMode(value: MarkdownOpenMode): Promise<boolean> {
    return this.#update(this.wordWrap, value);
  }

  reset() {
    this.wordWrap = false;
    this.markdownOpenMode = 'edit';
    this.persistent = false;
    this.loading = false;
    this.loaded = false;
    this.saving = false;
    this.error = '';
    this.#inflight = null;
  }
}

export const preferences = new PreferencesState();
