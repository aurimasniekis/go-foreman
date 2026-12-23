import { defineConfig, devices } from '@playwright/test'

// Each spec file gets its own server (e2e/server.ts through the baseURL
// fixture), so there is no webServer here.
//
// E2E_CHROMIUM_ARGS: extra Chromium flags for the Playwright tests, separated
// by spaces, for hosts where Chromium does not start with the defaults. Unset,
// as in CI, nothing changes.
const extraArgs = process.env.E2E_CHROMIUM_ARGS?.split(/\s+/).filter(Boolean) ?? []

export default defineConfig({
  testDir: './e2e',
  outputDir: 'test-results',
  fullyParallel: false,
  workers: process.env.CI ? 1 : 3,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: {
    trace: 'retain-on-failure',
    timezoneId: 'Europe/Vilnius',
    locale: 'en-GB',
    launchOptions: { args: extraArgs },
  },
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    { name: 'laptop', use: { ...devices['Desktop Chrome'], viewport: { width: 1024, height: 768 } } },
    // Size, touch and user agent of an iPhone, in Chromium.
    { name: 'phone', use: { ...devices['iPhone 14'], browserName: 'chromium', defaultBrowserType: 'chromium', viewport: { width: 390, height: 844 } } },
  ],
})
