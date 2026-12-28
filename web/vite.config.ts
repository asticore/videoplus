import { svelte } from '@sveltejs/vite-plugin-svelte'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [svelte()],
  build: { outDir: '../internal/web/dist', emptyOutDir: true },
  // For "npm run dev" next to a running server.
  server: { proxy: { '/api': 'http://127.0.0.1:8990' } },
})
