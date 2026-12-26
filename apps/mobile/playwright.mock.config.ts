import { defineConfig, devices } from '@playwright/test'

// Drives the real Expo web export with deterministic HTTP fixtures, no bank stack.
export default defineConfig({
  testDir: './e2e-mocked',
  timeout: 30_000,
  expect: { timeout: 10_000 },
  fullyParallel: true,
  reporter: process.env.CI ? 'github' : 'list',
  use: { ...devices['iPhone 15'], browserName: 'chromium', baseURL: 'http://localhost:8083', locale: 'pt-BR', trace: 'retain-on-failure' },
  webServer: { command: 'npx serve -s dist -l 8083', url: 'http://localhost:8083', reuseExistingServer: !process.env.CI },
})
