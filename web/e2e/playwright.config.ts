import { defineConfig } from '@playwright/test'
import { ROOT } from './chain'

// One worker: every flow shares the Adena profile and the chain state the
// earlier flows left behind.
export default defineConfig({
  testDir: '.',
  testMatch: '*.spec.ts',
  timeout: 300_000,
  expect: { timeout: 30_000 },
  workers: 1,
  fullyParallel: false,
  retries: 0,
  reporter: [['list']],
  outputDir: ROOT + '/.cache/webapp-e2e/results',
  use: { actionTimeout: 20_000 },
})
