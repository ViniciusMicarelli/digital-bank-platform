import { defineConfig, devices } from '@playwright/test'

// Browser tests of the online demo build: no backend, no Docker. `npm run e2e:demo` builds it
// (vite build --mode demo) and serves dist from the same sub-path as GitHub Pages.
const port = 4174
const baseURL = `http://127.0.0.1:${port}/digital-bank-platform/`

export default defineConfig({
  testDir: './e2e-demo',
  timeout: 60_000,
  expect: { timeout: 15_000 },
  fullyParallel: true,
  reporter: process.env.CI ? 'github' : 'list',
  use: { baseURL, colorScheme: process.env.COLOR_SCHEME === 'dark' ? 'dark' : 'light', locale: 'pt-BR', timezoneId: 'America/Sao_Paulo', trace: 'retain-on-failure' },
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'] }, testIgnore: /mobile|shots/ },
    { name: 'mobile', use: { ...devices['Pixel 7'] }, testMatch: /mobile/ },
    { name: 'shots-desktop', use: { ...devices['Desktop Chrome'] }, testMatch: /shots/ },
    { name: 'shots-mobile', use: { ...devices['Pixel 7'] }, testMatch: /shots/ },
  ],
  webServer: {
    command: `npm run build:demo && npx vite preview --mode demo --host 127.0.0.1 --port ${port} --strictPort`,
    url: baseURL,
    reuseExistingServer: !process.env.CI,
    timeout: 180_000,
  },
})
