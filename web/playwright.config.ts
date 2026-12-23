import { defineConfig } from '@playwright/test';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { OIDC_CLIENT_ID, OIDC_CLIENT_SECRET, OIDC_ISSUER, OIDC_SERVER_PORT, OIDC_SERVER_URL } from './e2e/oidcProvider';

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

/** A third server, which signs in through the provider of e2e/oidc.spec.ts (JSON is YAML, too). */
const oidcConfig = path.join(os.tmpdir(), `go-red-e2e-oidc-${OIDC_SERVER_PORT}.yaml`);
fs.writeFileSync(
  oidcConfig,
  JSON.stringify({
    adminAuth: {
      oidc: {
        name: 'Test ID',
        issuer: OIDC_ISSUER,
        clientId: OIDC_CLIENT_ID,
        clientSecret: OIDC_CLIENT_SECRET,
        redirectUrl: `${OIDC_SERVER_URL}/auth/oidc/callback`,
        users: [
          { group: 'admins', permissions: '*' },
          { email: 'finn@example.com', permissions: 'dashboard:home' },
        ],
      },
    },
  })
);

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
    {
      command: `cd .. && go build -o bin/go-red-e2e-oidc ./cmd/go-red && bin/go-red-e2e-oidc -port ${OIDC_SERVER_PORT} -data-dir "${dataDir}-oidc" -config "${oidcConfig}" -log-level warn`,
      url: `${OIDC_SERVER_URL}/api/health`,
      reuseExistingServer: false,
      timeout: 240_000,
    },
  ],
  projects: [{ name: 'chromium', use: { browserName: 'chromium' } }],
});
