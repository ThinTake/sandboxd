import { MediaQuery } from 'svelte/reactivity';

// Narrow screens switch the workbench to a single-pane layout with overlay
// drawers instead of side-by-side resizable panes.
export const isMobile = new MediaQuery('max-width: 767px');
