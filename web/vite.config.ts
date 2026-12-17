import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vite';

// The Go binary serves the built SPA from /ui/ via go:embed (internal/webui).
// adapter-static writes the fallback index.html plus assets to
// ../internal/webui/dist; scripts/clean.mjs removes stale hashed bundles first.
export default defineConfig({
  plugins: [
    tailwindcss(),
    sveltekit({
      adapter: adapter({
        pages: '../internal/webui/dist',
        assets: '../internal/webui/dist',
        fallback: 'index.html',
        strict: false,
      }),
      paths: { base: '/ui' },
      compilerOptions: { runes: true },
      version: { pollInterval: 0 },
    }),
  ],
  server: {
    proxy: {
      // Dev-only: forward API traffic (including terminal WebSocket
      // upgrades) to a locally running sandboxd.
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: true,
        ws: true,
      },
    },
  },
});
