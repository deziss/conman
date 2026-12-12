import { defineConfig, devices } from '@playwright/test';

// Visual pass: every API and WebSocket call is fulfilled by e2e/fixtures, so the
// served build never talks to a backend. Screenshots are written to
// UI_SCREENSHOT_DIR (default e2e-screens/) for the ui-visual workflow to upload.
//
// Two projects share the harness. `chromium` is the visual pass above and what
// `npm run test:visual` runs. `readme-screens` regenerates docs/images/*.png at
// 1600x1000 and 2x (3200x2000), and only runs through `npm run screens:readme`.
const PORT = 4173;

export default defineConfig({
  testDir: './e2e',
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  timeout: 60_000,
  expect: { timeout: 15_000 },
  reporter: process.env.CI ? [['list'], ['html', { open: 'never', outputFolder: 'playwright-report' }]] : [['list']],
  outputDir: 'test-results',
  use: {
    baseURL: `http://127.0.0.1:${PORT}`,
    viewport: { width: 1440, height: 900 },
    deviceScaleFactor: 1,
    trace: 'retain-on-failure',
    screenshot: 'off',
  },
  projects: [
    {
      name: 'chromium',
      testMatch: /visual\.spec\.ts$/,
      use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } },
    },
    {
      name: 'readme-screens',
      testMatch: /readme-screens\.spec\.ts$/,
      use: {
        ...devices['Desktop Chrome'],
        viewport: { width: 1600, height: 1000 },
        deviceScaleFactor: 2,
        colorScheme: 'dark',
        locale: 'en-US',
        timezoneId: 'UTC',
      },
    },
  ],
  webServer: {
    command: `npm run build && npx vite preview --host 127.0.0.1 --port ${PORT} --strictPort`,
    url: `http://127.0.0.1:${PORT}`,
    reuseExistingServer: !process.env.CI,
    timeout: 300_000,
    stdout: 'ignore',
    stderr: 'pipe',
  },
});
