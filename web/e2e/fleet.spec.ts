import { test, expect, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';

/**
 * Two servers of their own: one is the hub, the other joins it with a code
 * from the editor of the hub, is stopped, comes back and leaves.
 */

// After that of users.spec.ts.
const port = Number(process.env.GO_RED_E2E_PORT || 8081) + 6;
const hub = `http://localhost:${port}`;
const line = `http://localhost:${port + 1}`;
const PASSWORD = 'a long password';

const servers: Record<string, ChildProcess> = {};
const directories: Record<string, string> = {};

async function start(url: string, name: string) {
  directories[url] ??= mkdtempSync(path.join(os.tmpdir(), 'go-red-fleet-'));
  servers[url] = spawn(path.resolve('../bin/go-red-e2e'), ['-port', new URL(url).port, '-data-dir', directories[url], '-instance-name', name, '-instance-labels', 'plant=north', '-log-level', 'warn'], {
    env: { ...process.env, GORED_HTTP_NODE_PORT: '0' },
  });
  await expect.poll(() => fetch(`${url}/api/health`).then((r) => r.ok, () => false)).toBe(true);
}
async function stop(url: string) {
  const exited = new Promise((resolve) => servers[url].once('exit', resolve));
  servers[url].kill('SIGTERM');
  await exited;
}
test.beforeAll(async () => {
  await start(hub, 'Control room');
  await start(line, 'Line 1');
});
test.afterAll(async () => {
  for (const url of Object.keys(servers)) {
    await stop(url);
    rmSync(directories[url], { recursive: true, force: true });
  }
});

async function openFleet(page: Page) {
  await page.getByRole('button', { name: 'Main menu' }).click();
  await page.getByRole('menuitem', { name: 'Fleet…' }).click();
  return page.getByTestId('fleet-dialog');
}

test('a server joins a hub, which shows how it is', async ({ page, browser, request }) => {
  expect((await request.post(`${line}/api/flows`, { data: { id: 'press', name: 'Press' } })).ok()).toBeTruthy();
  expect((await request.post(`${hub}/auth/setup`, { data: { username: 'ada', password: PASSWORD } })).ok()).toBeTruthy();
  await page.goto(`${hub}/`);
  await page.getByTestId('login-username').fill('ada');
  await page.getByTestId('login-password').fill(PASSWORD);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByTestId('ws-status').last()).toHaveAttribute('data-state', 'connected');
  const fleet = await openFleet(page);
  await fleet.getByRole('button', { name: 'Add a server' }).click();
  const code = (await fleet.getByText(/^[2-9A-Z]{4}-[2-9A-Z]{4}-[2-9A-Z]{4}$/).textContent())!;

  const other = await (await browser.newContext()).newPage();
  await other.goto(`${line}/`);
  const own = await openFleet(other);
  await expect(own.getByText('This server has no logins')).toBeVisible();
  await own.getByRole('tab', { name: 'Hub of this server' }).click();
  await own.getByLabel('Address of the hub').fill(hub);
  await own.getByLabel('Code').fill('AAAA-AAAA-AAAA');
  await own.getByRole('button', { name: 'Join' }).click();
  await expect(own.getByRole('alert')).toContainText('This code is wrong');
  await own.getByLabel('Code').fill(code.toLowerCase());
  await own.getByRole('button', { name: 'Join' }).click();
  await expect(own.getByTestId('hub-link')).toHaveAttribute('data-connected', 'true');

  const row = fleet.getByTestId('fleet-server');
  await expect(row).toHaveAttribute('data-state', 'online');
  await expect(row).toContainText('Line 1');
  await expect(row).toContainText('plant=north');
  await expect(row).toContainText('0 of 1 flows running');

  await stop(line);
  await expect(row).toHaveAttribute('data-state', 'stopped');
  await start(line, 'Line 1');
  await expect(row).toHaveAttribute('data-state', 'online');

  await expect(own.getByTestId('hub-link')).toHaveAttribute('data-connected', 'true');
  await own.getByRole('button', { name: 'Leave the hub' }).click();
  await own.getByRole('button', { name: 'Really leave?' }).click();
  await expect(own.getByTestId('hub-form')).toBeVisible();
  await expect(row).toHaveCount(0);
});
