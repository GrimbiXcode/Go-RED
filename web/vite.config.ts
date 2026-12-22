import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';
import fs from 'node:fs';
import path from 'path';

const outDir = path.resolve(__dirname, '../internal/webui/dist');

// emptyOutDir wipes the placeholder that keeps the (otherwise ignored) embed
// directory in git; put it back after every build so `go build` works on a
// fresh checkout and `git status` stays clean.
const keepPlaceholder: Plugin = {
  name: 'go-red-keep-placeholder',
  closeBundle() {
    fs.writeFileSync(path.join(outDir, '.gitkeep'), '');
  },
};

// The dashboards (/d/<id>) are a page of their own; the Go server does the
// same in spaHandler.
const dashboardPage: Plugin = {
  name: 'go-red-dashboard-page',
  configureServer(server) {
    server.middlewares.use((req, _res, next) => {
      if (/^\/d(\/|\?|$)/.test(req.url ?? '')) req.url = '/dashboard.html';
      next();
    });
  },
};

export default defineConfig({
  plugins: [react(), keepPlaceholder, dashboardPage],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  build: {
    // The Go binary embeds this directory (internal/webui/embed.go).
    outDir,
    emptyOutDir: true,
    sourcemap: true,
    rollupOptions: {
      input: { index: path.resolve(__dirname, 'index.html'), dashboard: path.resolve(__dirname, 'dashboard.html') },
    },
  },
  server: {
    port: 5173,
    proxy: {
      // The Host header is passed through on purpose: the server's origin
      // policy compares it with the browser's Origin (localhost:5173).
      '/api': {
        target: 'http://localhost:8080',
        ws: true,
      },
      '/auth': {
        target: 'http://localhost:8080',
      },
      '/context': {
        target: 'http://localhost:8080',
      },
      '/ws': {
        target: 'ws://localhost:8080',
        ws: true,
      },
    },
  },
});