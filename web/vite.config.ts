import { svelte } from '@sveltejs/vite-plugin-svelte'
import { defineConfig } from 'vite'

// The Go binary serves the built bundle from /ui/ via go:embed, so assets
// must be referenced relative to that base and the build output must land in
// internal/webui/dist (where embed.go picks it up).
// https://vite.dev/config/
export default defineConfig({
  base: '/ui/',
  plugins: [svelte()],
  build: {
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      // Dev-only: forward API traffic (including the terminal WebSocket
      // upgrade) to a locally running sandboxd.
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: true,
        ws: true,
      },
    },
  },
})
