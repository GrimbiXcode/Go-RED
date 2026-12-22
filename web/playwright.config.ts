import { defineConfig } from '@playwright/test';
import os from 'node:os';
import path from 'node:path';

/**
 * End-to-end tests run the real Go server (built from ../cmd/go-red) with a
 * fresh data directory. The binary embeds the editor build from
 * ../internal/webui/dist (where `npm run build` writes it) at compile time,
 * so run `npm run build` first, or `npm run e2e:full`.
 */

const port = Number(process.env.GO_RED_E2E_PORT || 8081);
/** Port of the server with users; e2e/auth.spec.ts reads it from GO_RED_E2E_USERS_PORT. */
const usersPort = Number(process.env.GO_RED_E2E_USERS_PORT || port + 1);
const dataDir = process.env.GO_RED_E2E_DATA || path.join(os.tmpdir(), `go-red-e2e-${process.pid}`);

export default defineConfig({
  testDir: './e2e',
  timeout: 60_000,
  expect: { timeout: 10_000 },
  fullyParallel: false,
  workers: 1,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [['github'], ['list']] : 'list',
  use: {
    baseURL: `http://localhost:${port}`,
    trace: 'retain-on-failure',
    viewport: { width: 1440, height: 900 },
  },
  webServer: [
    {
      command: `cd .. && go build -o bin/go-red-e2e ./cmd/go-red && bin/go-red-e2e -port ${port} -http-allow-anonymous /e2e-hook -data-dir "${dataDir}" -log-level warn`,
      url: `http://localhost:${port}/api/health`,
      reuseExistingServer: false,
      timeout: 240_000,
    },
    {
      // A second server with users (e2e/fixtures/users.yaml) for e2e/auth.spec.ts.
      command: `cd .. && go build -o bin/go-red-e2e-users ./cmd/go-red && bin/go-red-e2e-users -port ${usersPort} -data-dir "${dataDir}-users" -config web/e2e/fixtures/users.yaml -log-level warn`,
      url: `http://localhost:${usersPort}/api/health`,
      reuseExistingServer: false,
      timeout: 240_000,
    },
  ],
  projects: [{ name: 'chromium', use: { browserName: 'chromium' } }],
});
