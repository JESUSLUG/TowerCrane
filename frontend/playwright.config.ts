import { defineConfig, devices } from '@playwright/test'

/**
 * End-to-end QA against a running TowerCrane (front + back + Postgres).
 *
 *   E2E_EMAIL=admin@example.com E2E_PASSWORD=... npm run e2e
 *
 * E2E_BASE_URL defaults to the Vite dev server. The user must be an admin
 * that signs in with email and password (GitHub OAuth can't be automated).
 * See e2e/README.md.
 */
export default defineConfig({
  testDir: './e2e',
  fullyParallel: false, // the tests share one backend and change its state
  workers: 1,
  retries: 0,
  reporter: [['list'], ['html', { open: 'never' }]],
  use: {
    baseURL: process.env.E2E_BASE_URL || 'http://localhost:5173',
    viewport: { width: 1366, height: 900 },
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
  },
  projects: [
    { name: 'setup', testMatch: /auth\.setup\.ts/ },
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'], viewport: { width: 1366, height: 900 }, storageState: 'e2e/.auth/admin.json' },
      dependencies: ['setup'],
    },
  ],
})
