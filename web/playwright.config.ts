import { defineConfig } from '@playwright/test';

// One case, one browser. Playwright starts and stops the stub itself, so
// pnpm test:e2e needs nothing but a prior pnpm build.
//
// CI does not run this yet. The web job installs, typechecks, tests and builds,
// and has no browser download; the plan asks for a Playwright case, so it lives
// here and is run with pnpm test:e2e. The PR body says so.
export default defineConfig({
  testDir: './e2e',
  timeout: 30_000,
  fullyParallel: false,
  reporter: [['list']],
  use: {
    baseURL: 'http://127.0.0.1:' + (process.env.E2E_PORT ?? 4317),
    trace: 'retain-on-failure',
  },
  webServer: {
    command: 'node e2e/stub-server.mjs',
    url: 'http://127.0.0.1:' + (process.env.E2E_PORT ?? 4317) + '/api/session',
    reuseExistingServer: !process.env.CI,
    stdout: 'pipe',
  },
  projects: [{ name: 'chromium', use: { browserName: 'chromium' } }],
});
