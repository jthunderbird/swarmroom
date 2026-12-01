import { defineConfig } from 'vite';

// The Go binary embeds the build output (internal/server/dist).
export default defineConfig({
  base: './',
  build: { outDir: '../internal/server/dist', emptyOutDir: true, chunkSizeWarningLimit: 900 },
  server: { proxy: { '/api': { target: 'http://127.0.0.1:7878', ws: true }, '/hivewire': 'http://127.0.0.1:7878', '/promptpad': 'http://127.0.0.1:7878' } },
});
