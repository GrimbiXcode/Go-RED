import { test, expect } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';

/**
 * Safe from the start: this file starts its own servers with the binary that
 * playwright.config.ts built. One listens on the network without users, so it
 * is locked until the first user is created with the code from its log; one
 * only answers this computer and gets its first user from the status bar.
 */

// After those of playwright.config.ts and oidcProvider.ts.
const port = Number(process.env.GO_RED_E2E_PORT || 8081) + 4;
const base = `http://localhost:${port}`;
const PASSWORD = 'a long password';

let server: ChildProcess | undefined;
let dataDir = '';

/** Starts a server and returns what it logs until it answers. */
async function start(...args: string[]): Promise<string> {
  let log = '';
  const child = spawn(path.resolve('../bin/go-red-e2e'), ['-port', String(port), '-data-dir', dataDir, ...args], { env: { ...process.env, GORED_HTTP_NODE_PORT: '0' } });
  server = child;
  child.stdout.on('data', (chunk) => (log += chunk));
  child.stderr.on('data', (chunk) => (log += chunk));
  await expect.poll(() => fetch(`${base}/api/health`).then((r) => r.ok, () => false)).toBe(true);
  await expect.poll(() => log).toMatch(/no users yet|no access protection|logins travel/);
  return log;
}

async function stop() {
  const child = server;
  server = undefined;
  if (!child || child.exitCode !== null) return;
  await new Promise((resolve) => {
    child.once('exit', resolve);
    child.kill('SIGTERM');
  });
}

test.beforeEach(() => {
  dataDir = mkdtempSync(path.join(os.tmpdir(), 'go-red-setup-'));
});
test.afterEach(async () => {
  await stop();
  rmSync(dataDir, { recursive: true, force: true });
});

test('a server on the network is locked until the first user is created with the code', async ({ page, request }) => {
  const code = /setupCode=(\S+)/.exec(await start('-host', '0.0.0.0'))?.[1] ?? '';
  expect(code).toMatch(/^[2-9A-Z]{5}-[2-9A-Z]{5}$/);
  expect((await request.get(`${base}/api/flows`)).status()).toBe(401);

  await page.goto(`${base}/`);
  await page.getByTestId('setup-code').fill('AAAAA-AAAAA');
  await page.getByTestId('setup-username').fill('ada');
  await page.getByTestId('setup-password').fill(PASSWORD);
  await page.getByTestId('setup-again').fill(PASSWORD);
  await page.getByRole('button', { name: 'Create user' }).click();
  await expect(page.getByTestId('setup-error')).toContainText('Wrong setup code');

  await page.getByTestId('setup-code').fill(code);
  await page.getByRole('button', { name: 'Create user' }).click();
  await expect(page.getByTestId('setup-dialog')).toBeHidden();
  await expect(page.getByTestId('ws-status').last()).toHaveAttribute('data-state', 'connected');
  await page.getByRole('button', { name: 'Main menu' }).click();
  await expect(page.getByText('Signed in as ada')).toBeVisible();
  expect((await request.get(`${base}/api/flows`)).status()).toBe(401);

  await stop();
  expect(await start('-host', '0.0.0.0')).not.toContain('setupCode');
  await page.reload();
  await expect(page.getByTestId('ws-status').last()).toHaveAttribute('data-state', 'connected');
});

test('an open server gets its first user from the status bar and closes every other page', async ({ page, browser }) => {
  await start();
  const other = await (await browser.newContext()).newPage();
  await other.goto(`${base}/`);
  await expect(other.getByTestId('ws-status').last()).toHaveAttribute('data-state', 'connected');

  await page.goto(`${base}/`);
  await page.getByTestId('setup-open').click();
  await expect(page.getByTestId('setup-code')).toHaveCount(0);
  await page.getByTestId('setup-username').fill('ada');
  await page.getByTestId('setup-password').fill(PASSWORD);
  await page.getByTestId('setup-again').fill(PASSWORD);
  await page.getByRole('button', { name: 'Create user' }).click();
  await expect(page.getByTestId('setup-open')).toHaveCount(0);
  await expect(page.getByTestId('ws-status').last()).toHaveAttribute('data-state', 'connected');

  await expect(other.getByTestId('ws-status').last()).not.toHaveAttribute('data-state', 'connected');
  await other.reload();
  await expect(other.getByTestId('login-username')).toBeVisible();
  await other.context().close();
});
