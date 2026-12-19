import { getWorkspace, updateWorkspace, type WorkspaceInfo } from '#lib/api.js';

type SwitchHandlers = {
  beforeSwitch: () => Promise<void>;
  afterSwitch: () => Promise<void>;
};

class WorkspaceState {
  dir = $state('');
  defaultDir = $state('');
  persistent = $state(false);
  loading = $state(false);
  loaded = $state(false);
  switching = $state(false);
  error = $state('');
  revision = $state(0);
  #inflight: Promise<void> | null = null;
  #handlers: SwitchHandlers | null = null;

  #apply(info: WorkspaceInfo) {
    const nextDir = info.workspace_dir ?? '';
    const changed = nextDir !== this.dir;
    this.dir = nextDir;
    this.defaultDir = info.default_dir ?? '';
    this.persistent = info.persistent === true;
    if (changed) this.revision += 1;
  }

  setHandlers(handlers: SwitchHandlers) {
    this.#handlers = handlers;
  }

  clearHandlers() {
    this.#handlers = null;
  }

  async load(): Promise<void> {
    if (this.#inflight) return this.#inflight;
    if (this.loaded) return;
    this.loading = true;
    this.error = '';
    this.#inflight = (async () => {
      try {
        this.#apply(await getWorkspace());
        this.loaded = true;
      } catch (err) {
        this.error = err instanceof Error ? err.message : 'Failed to load workspace directory.';
      } finally {
        this.loading = false;
        this.#inflight = null;
      }
    })();
    return this.#inflight;
  }

  async switchTo(path: string): Promise<boolean> {
    if (this.switching) return false;
    const target = path.trim();
    if (!target) {
      this.error = 'Directory path is required.';
      return false;
    }
    this.switching = true;
    this.error = '';
    try {
      if (this.#handlers) await this.#handlers.beforeSwitch();
      const info = await updateWorkspace(target);
      this.#apply(info);
      this.loaded = true;
      if (this.#handlers) await this.#handlers.afterSwitch();
      return true;
    } catch (err) {
      this.error = err instanceof Error ? err.message : 'Could not open that directory.';
      return false;
    } finally {
      this.switching = false;
    }
  }

  clearError() {
    this.error = '';
  }

  reset() {
    this.dir = '';
    this.defaultDir = '';
    this.persistent = false;
    this.loading = false;
    this.loaded = false;
    this.switching = false;
    this.error = '';
    this.revision = 0;
    this.#inflight = null;
  }
}

export const workspaceStore = new WorkspaceState();
