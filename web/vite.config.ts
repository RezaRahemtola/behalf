import { writeFileSync } from 'node:fs'
import { configDefaults, defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

// Origin is rewritten to the bridge's baseURL: POSTs are same-origin only.
const bridge = process.env.BEHALF_BRIDGE ?? 'http://127.0.0.1:8090'
const proxy = Object.fromEntries(
  ['/api/', '/agents/', '/a/', '/pay/'].map((p) => [
    `^${p}`,
    { target: bridge, changeOrigin: true, headers: { Origin: bridge } },
  ]),
)

export default defineConfig({
  base: '/app/',
  plugins: [
    react(),
    tailwindcss(),
    {
      // emptyOutDir removes the tracked .gitkeep that keeps the Go embed valid.
      name: 'keep-appdist-gitkeep',
      apply: 'build',
      closeBundle() {
        writeFileSync(new URL('../bridge/internal/web/appdist/.gitkeep', import.meta.url), '')
      },
    },
  ],
  build: {
    outDir: '../bridge/internal/web/appdist',
    emptyOutDir: true,
    assetsInlineLimit: 0,
  },
  server: { proxy },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test-setup.ts'],
    globals: false,
    // web/e2e is Playwright with the real Adena (make web-e2e).
    exclude: [...configDefaults.exclude, 'e2e/**'],
  },
})
