import { defineConfig } from '@playwright/test';

const baseURL = process.env.PLAYWRIGHT_BASE_URL ?? 'http://127.0.0.1:3000';

export default defineConfig({
  testDir: './tests',
  // Limit concurrent fixtures. Each case owns its gateway and PostgreSQL.
  workers: 2,
  webServer: process.env.PLAYWRIGHT_BASE_URL ? undefined : {
    command: 'pnpm start',
    env: {HOSTNAME:'127.0.0.1',PORT:'3000',NEXT_TELEMETRY_DISABLED:'1'},
    url:baseURL,
    reuseExistingServer:true,
    timeout:30_000,
  },
  timeout: 30_000,
  use: {
    baseURL,
    headless: true,
    serviceWorkers: 'block',
  },
});
