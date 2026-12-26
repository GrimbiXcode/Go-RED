import { test, expect, type Page } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';

/**
 * Users and their rights in the editor, against a server of its own: an
 * administrator adds somebody who may edit and deploy the flows of one area
 * and somebody who only edits; both see what they may not do, and the server
 * refuses it.
 */

// After that of setup.spec.ts.
const base = `http://localhost:${Number(process.env.GO_RED_E2E_PORT || 8081) + 5}`;
const PASSWORD = 'a long password';

let server: ChildProcess;
let dataDir = '';

test.beforeAll(async () => {
  dataDir = mkdtempSync(path.join(os.tmpdir(), 'go-red-users-'));
  server = spawn(path.resolve('../bin/go-red-e2e'), ['-port', new URL(base).port, '-data-dir', dataDir, '-log-level', 'warn'], { env: { ...process.env, GORED_HTTP_NODE_PORT: '0' } });
  await expect.poll(() => fetch(`${base}/api/health`).then((r) => r.ok, () => false)).toBe(true);
});
test.afterAll(async () => {
  const exited = new Promise((resolve) => server.once('exit', resolve));
  server.kill('SIGTERM');
  await exited;
  rmSync(dataDir, { recursive: true, force: true });
});

async function signIn(page: Page, user: string, password = PASSWORD) {
  await page.goto(`${base}/`);
  await page.getByTestId('login-username').fill(user);
  await page.getByTestId('login-password').fill(password);
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByTestId('ws-status').last()).toHaveAttribute('data-state', 'connected');
}

async function menu(page: Page, item: string) {
  await page.getByRole('button', { name: 'Main menu' }).click();
  await page.getByRole('menuitem', { name: item }).click();
}

test('rights for areas, for editing and for deploying', async ({ page, browser, request }) => {
  const flow = (id: string) => ({ nodes: { [`${id}-n`]: { id: `${id}-n`, type: 'inject', name: 'Go', position: { x: 200, y: 120 }, config: {}, disabled: false } } });
  for (const id of ['hall', 'office']) {
    expect((await request.post(`${base}/api/flows`, { data: { id, name: `Flow ${id}` } })).ok()).toBeTruthy();
    expect((await request.put(`${base}/api/flows/${id}`, { data: flow(id) })).ok()).toBeTruthy();
  }
  expect((await request.post(`${base}/auth/setup`, { data: { username: 'ada', password: PASSWORD } })).ok()).toBeTruthy();

  // The administrator adds two users and puts a flow into an area.
  await signIn(page, 'ada');
  await menu(page, 'Users…');
  const dialog = page.getByTestId('users-dialog');
  const form = page.getByTestId('user-form');
  await dialog.getByRole('tab', { name: 'Areas' }).click();
  await dialog.getByLabel('Area of Flow hall').fill('press');
  await dialog.getByLabel('Area of Flow hall').press('Enter');
  await dialog.getByRole('tab', { name: 'Users' }).click();
  await dialog.getByRole('button', { name: 'Add a user' }).click();
  await form.getByLabel('User name').fill('ben');
  await form.getByLabel('Password').fill(PASSWORD);
  await form.getByLabel(/^Edit flows/).selectOption('areas');
  await form.getByRole('button', { name: '+ press' }).click();
  await form.getByLabel(/^Deploy flows/).selectOption('areas');
  await form.getByRole('button', { name: '+ press' }).click();
  await form.getByRole('button', { name: 'Create' }).click();
  await expect(dialog).toContainText('Edit: press · Deploy: press');
  await dialog.getByRole('button', { name: 'Add a user' }).click();
  await form.getByLabel('User name').fill('cleo');
  await form.getByLabel('Password').fill(PASSWORD);
  await form.getByRole('button', { name: 'Create' }).click();
  await expect(dialog).toContainText('Edit: all');

  // Ben changes and deploys the flow of the area, and only looks at the other.
  const bens = await (await browser.newContext()).newPage();
  await signIn(bens, 'ben');
  await bens.getByTestId('flow-tab-hall').click();
  const node = bens.locator('.react-flow__node').first();
  await expect(node).toBeVisible();
  await node.click();
  await bens.keyboard.press('ArrowRight');
  await expect(bens.getByTestId('save-state')).toHaveAttribute('data-state', 'idle');
  await bens.getByTestId('deploy-button').click();
  await expect(bens.getByText('Flow deployed')).toBeVisible();
  await expect(bens.getByTestId('read-only')).toHaveCount(0);

  await bens.getByTestId('flow-tab-office').click();
  await expect(bens.getByTestId('read-only')).toHaveText('View only');
  await expect(node).toBeVisible();
  await node.click();
  await bens.keyboard.press('Delete');
  await expect(node).toBeVisible();
  await expect(bens.getByTestId('deploy-button')).toBeDisabled();
  await expect(bens.getByRole('button', { name: 'Stop' })).toBeDisabled();
  await node.dblclick();
  await expect(bens.getByTestId('config-done')).toBeDisabled();
  await bens.keyboard.press('Escape');
  await bens.getByRole('button', { name: 'Main menu' }).click();
  await expect(bens.getByRole('menuitem', { name: 'Change password…' })).toBeVisible();
  for (const item of ['Users…', 'Devices…', 'Audit log…', 'Import…']) await expect(bens.getByRole('menuitem', { name: item })).toHaveCount(0);
  await bens.keyboard.press('Escape');

  // A flow of Ben's is in the area; one moved into it opens up without a reload.
  await bens.getByRole('button', { name: 'New flow' }).click();
  await expect(bens.getByTestId('canvas-add')).toBeVisible();
  await bens.getByTestId('flow-tab-office').click();
  await expect(bens.getByTestId('read-only')).toBeVisible();
  await dialog.getByRole('tab', { name: 'Areas' }).click();
  await dialog.getByLabel('Area of Flow office').fill('press');
  await dialog.getByLabel('Area of Flow office').press('Enter');
  await expect(bens.getByTestId('read-only')).toHaveCount(0);

  // Cleo edits, but does not decide what runs.
  const cleos = await (await browser.newContext()).newPage();
  await signIn(cleos, 'cleo');
  await cleos.getByTestId('flow-tab-hall').click();
  await expect(cleos.getByTestId('read-only')).toHaveCount(0);
  await cleos.locator('.react-flow__node').first().click();
  await cleos.keyboard.press('ArrowRight');
  await expect(cleos.getByTestId('save-state')).toHaveAttribute('data-state', 'idle');
  await expect(cleos.getByTestId('deploy-button')).toBeDisabled();
  await expect(cleos.getByTestId('deploy-button')).toHaveAttribute('title', 'You do not have the right to decide what runs here');
  await expect(cleos.getByRole('button', { name: 'Inject a message now' })).toBeDisabled();
  const token = await cleos.evaluate(() => Object.values(localStorage).find((value) => /^[\w-]{30,}$/.test(value)));
  expect(token).toBeTruthy();
  const refused = await request.post(`${base}/api/flows/hall/deploy`, { headers: { Authorization: `Bearer ${token}` } });
  expect(refused.status()).toBe(403);

  // A new password of one's own ends the other logins, not this one.
  await menu(cleos, 'Change password…');
  await cleos.getByLabel('Current password').fill(PASSWORD);
  await cleos.getByLabel('New password').fill('another long password');
  await cleos.getByLabel('Repeat the password').fill('another long password');
  await cleos.getByRole('button', { name: 'Save' }).click();
  await expect(cleos.getByText('Password changed')).toBeVisible();
  await cleos.reload();
  await expect(cleos.getByTestId('ws-status').last()).toHaveAttribute('data-state', 'connected');

  // Who loses rights is signed out at once.
  await dialog.getByRole('tab', { name: 'Users' }).click();
  await dialog.getByRole('button', { name: 'Change ben' }).click();
  await form.getByLabel(/^Dashboards only/).check();
  await form.getByRole('combobox').first().selectOption('view');
  await form.getByRole('button', { name: 'Save' }).click();
  await expect(bens.getByTestId('login-username')).toBeVisible({ timeout: 5_000 });
  await dialog.getByRole('button', { name: 'Delete cleo' }).click();
  await dialog.getByRole('button', { name: 'Really delete?' }).click();
  await expect(dialog.getByTestId('user-entry')).toHaveCount(2);

  await dialog.getByRole('button', { name: 'Close' }).click();
  await menu(page, 'Audit log…');
  const log = page.getByTestId('audit-dialog');
  await expect(log).toContainText('ada · Created the user ben');
  await expect(log.getByTestId('audit-entry').filter({ hasText: 'cleo' }).filter({ hasText: 'Refused' }).first()).toBeVisible();
  await bens.context().close();
  await cleos.context().close();
});
