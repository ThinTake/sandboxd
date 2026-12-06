// Type shims for the few monaco-editor ESM subpaths used by FileEditor.svelte
// that ship without adjacent .d.ts files (the language register modules have
// empty .d.ts files, and `*?worker` imports are covered by vite/client types).

declare module 'monaco-editor/language/json/monaco.contribution' {
  export {};
}
