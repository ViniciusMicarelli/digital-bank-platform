/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath } from 'node:url'

// The API gateway runs on :8000 (make up). Proxying keeps the app and the
// API on one origin: no CORS, and cookies/headers behave as in production.
const gateway = process.env.GATEWAY_URL ?? 'http://127.0.0.1:8000'

export default defineConfig(({ mode }) => {
  // The online demo: `vite build --mode demo` (npm run build:demo). The bank runs in the browser
  // (src/demo) and is served from a sub-path of GitHub Pages. VITE_DEMO is replaced at build time,
  // so the normal build, the Docker image and the nginx policy keep no demo code.
  const demo = mode === 'demo' || process.env.VITE_DEMO === '1'
  return {
    base: demo ? (process.env.DEMO_BASE ?? '/digital-bank-platform/') : '/',
    define: { 'import.meta.env.VITE_DEMO': demo ? '"1"' : 'undefined' },
    plugins: [react(), tailwindcss()],
    resolve: { alias: { '@bank/core': fileURLToPath(new URL('../../packages/ts-core/src/index.ts', import.meta.url)) } },
    server: {
      fs: { allow: ['../..'] },
      port: 5173,
      proxy: {
        '/v1': { target: gateway, changeOrigin: true },
        '/pix/qr': { target: gateway, changeOrigin: true },
      },
    },
    test: {
      environment: 'jsdom',
      setupFiles: ['./src/test/setup.ts'],
      include: ['src/**/*.test.ts', '../../packages/ts-core/src/**/*.test.ts'],
    },
  }
})
