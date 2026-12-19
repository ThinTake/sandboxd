import type { PaneAPI } from 'paneforge';

export type SidebarTab = 'files' | 'git' | 'monitor' | 'processes' | 'settings';

export interface UiSnapshot {
  sidebarTab: SidebarTab;
  sidebarCollapsed: boolean;
  sidebarPct: number;
  terminalPanelOpen: boolean;
  terminalPct: number;
}

function clamp(n: number, lo: number, hi: number): number {
  return Math.min(hi, Math.max(lo, Number.isFinite(n) ? n : lo));
}

export class UiState {
  sidebarTab = $state<SidebarTab>('files');
  sidebarCollapsed = $state(false);
  sidebarPct = $state(25);
  terminalPanelOpen = $state(true);
  terminalPct = $state(28);
  openFolderDialog = $state(false);

  // Pane APIs are injected by Workbench after the Resizable panes mount.
  // Plain fields: they are imperative handles, not reactive state.
  #sidebarPane: PaneAPI | null = null;
  #terminalPane: PaneAPI | null = null;

  attachSidebar(pane: PaneAPI) {
    this.#sidebarPane = pane;
    if (this.sidebarCollapsed) queueMicrotask(() => pane.collapse());
  }

  attachTerminal(pane: PaneAPI) {
    this.#terminalPane = pane;
    if (!this.terminalPanelOpen) queueMicrotask(() => pane.collapse());
  }

  detachPanes() {
    this.#sidebarPane = null;
    this.#terminalPane = null;
  }

  setSidebarCollapsed(collapsed: boolean) {
    this.sidebarCollapsed = collapsed;
  }

  toggleSidebar() {
    const next = !this.sidebarCollapsed;
    this.sidebarCollapsed = next;
    const pane = this.#sidebarPane;
    if (!pane) return;
    if (next) pane.collapse();
    else pane.expand();
  }

  openSidebarTab(tab: SidebarTab) {
    this.sidebarTab = tab;
    if (this.sidebarCollapsed) {
      this.sidebarCollapsed = false;
      this.#sidebarPane?.expand();
    }
  }

  setTerminalPanelOpen(open: boolean) {
    if (this.terminalPanelOpen === open) return;
    this.terminalPanelOpen = open;
    const pane = this.#terminalPane;
    if (!pane) return;
    if (open) pane.expand();
    else pane.collapse();
  }

  toggleTerminalPanel() {
    this.setTerminalPanelOpen(!this.terminalPanelOpen);
  }

  onSidebarLayout(layout: number[]) {
    const size = layout[0] ?? 0;
    if (size > 0 && !this.sidebarCollapsed) this.sidebarPct = clamp(size, 14, 45);
  }

  onMainLayout(layout: number[]) {
    const size = layout[1] ?? 0;
    const editor = layout[0] ?? 0;
    if (size > 0 && editor > 0 && this.terminalPanelOpen) this.terminalPct = clamp(size, 12, 65);
  }

  restore(input: Partial<UiSnapshot> | undefined) {
    if (!input) return;
    if (
      input.sidebarTab === 'files' ||
      input.sidebarTab === 'git' ||
      input.sidebarTab === 'monitor' ||
      input.sidebarTab === 'processes' ||
      input.sidebarTab === 'settings'
    ) {
      this.sidebarTab = input.sidebarTab;
    }
    if (typeof input.sidebarCollapsed === 'boolean') this.sidebarCollapsed = input.sidebarCollapsed;
    if (typeof input.terminalPanelOpen === 'boolean') this.terminalPanelOpen = input.terminalPanelOpen;
    if (typeof input.sidebarPct === 'number') this.sidebarPct = clamp(input.sidebarPct, 14, 45);
    if (typeof input.terminalPct === 'number') this.terminalPct = clamp(input.terminalPct, 12, 65);
  }

  reset() {
    this.sidebarTab = 'files';
    this.sidebarCollapsed = false;
    this.sidebarPct = 25;
    this.terminalPanelOpen = true;
    this.terminalPct = 28;
    this.openFolderDialog = false;
    this.#sidebarPane = null;
    this.#terminalPane = null;
  }

  snapshot(): UiSnapshot {
    return {
      sidebarTab: this.sidebarTab,
      sidebarCollapsed: this.sidebarCollapsed,
      sidebarPct: this.sidebarPct,
      terminalPanelOpen: this.terminalPanelOpen,
      terminalPct: this.terminalPct,
    };
  }
}

export const ui = new UiState();
