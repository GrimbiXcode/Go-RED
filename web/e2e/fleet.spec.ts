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
  test.slow(); // servers report every few seconds
  const flow = {
    id: 'press',
    name: 'Press',
    nodes: {
      i: { id: 'i', type: 'inject', name: '', position: { x: 0, y: 0 }, config: { injectOnce: true, payload: { payload: 'from the line' } }, disabled: false },
      d: { id: 'd', type: 'debug', name: 'Out', position: { x: 200, y: 0 }, config: { active: true }, disabled: false },
    },
    connections: [{ id: 'c', sourceNode: 'i', sourcePort: 'output', targetNode: 'd', targetPort: 'input' }],
  };
  expect((await request.post(`${line}/api/flows`, { data: { id: 'press', name: 'Press' } })).ok()).toBeTruthy();
  expect((await request.put(`${line}/api/flows/press`, { data: flow })).ok()).toBeTruthy();
  expect((await request.post(`${line}/api/flows/press/deploy`)).ok()).toBeTruthy();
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
  await expect(row).toContainText('1 of 1 flows running');

  // The log and debug output only show where the server allows it.
  await fleet.getByRole('button', { name: 'Details of Line 1' }).click();
  await expect(row).toContainText('does not let its hub see the log or debug output');
  for (const what of [/See the log of this server/, /See the debug output of the flows/]) {
    await own.getByLabel(what).click();
    await expect(own.getByLabel(what)).toBeChecked();
  }
  await fleet.getByRole('button', { name: 'Show log' }).click();
  const watch = page.getByTestId('server-watch');
  await expect(watch.getByTestId('watch-state')).toHaveAttribute('data-state', 'live');
  await page.keyboard.press('Escape');
  await expect(watch).toHaveCount(0);
  await fleet.getByRole('button', { name: 'Show debug output' }).click();
  await expect(watch.getByTestId('debug-message')).toContainText('from the line');
  await own.getByLabel(/See the debug output of the flows/).click();
  await expect(watch.getByRole('status')).toContainText('does not allow this');
  await page.keyboard.press('Escape');

  // A flow of the hub goes to the server once that allows it, and back.
  const token = (await (await request.post(`${hub}/auth/token`, { form: { client_id: 'node-red-editor', grant_type: 'password', username: 'ada', password: PASSWORD } })).json()).access_token;
  const headers = { Authorization: `Bearer ${token}` };
  expect((await request.post(`${hub}/api/flows`, { data: { id: 'oven', name: 'Oven' }, headers })).ok()).toBeTruthy();
  expect((await request.put(`${hub}/api/flows/oven`, { data: { nodes: flow.nodes, connections: flow.connections }, headers })).ok()).toBeTruthy();
  await fleet.getByRole('tab', { name: 'Rollouts' }).click();
  await fleet.getByRole('button', { name: 'New rollout' }).click();
  await fleet.getByLabel('Name', { exact: true }).fill('First');
  await fleet.getByLabel('Oven').check();
  await fleet.getByLabel(/^Line 1/).check();
  await fleet.getByLabel(/^Trial in minutes/).fill('0');
  await fleet.getByRole('button', { name: 'Start' }).click();
  const rollout = fleet.getByTestId('rollout');
  await expect(rollout.getByTestId('rollout-target')).toContainText('Does not allow rollouts');
  await own.getByLabel(/Roll out flows to this server/).click();
  await expect(rollout).toHaveAttribute('data-state', 'done', { timeout: 20000 });
  await expect.poll(async () => ((await (await request.get(`${line}/api/flows`)).json()) as { id: string; status: string }[]).find((f) => f.id === 'oven')?.status).toBe('running');
  await rollout.getByRole('button', { name: 'Undo on all servers' }).click();
  await rollout.getByRole('button', { name: 'Really undo?' }).click();
  await expect(rollout).toHaveAttribute('data-state', 'undone', { timeout: 20000 });
  expect((await request.get(`${line}/api/flows/oven`)).status()).toBe(404);
  await fleet.getByRole('tab', { name: 'Servers', exact: true }).click();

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

test('a server takes over from another', async ({ page, browser, request }) => {
  test.slow();
  const twins = [`http://localhost:${port + 2}`, `http://localhost:${port + 3}`];
  // The first test made the login; run alone, there is none.
  await request.post(`${hub}/auth/setup`, { data: { username: 'ada', password: PASSWORD } });
  const token = (await (await request.post(`${hub}/auth/token`, { form: { client_id: 'node-red-editor', grant_type: 'password', username: 'ada', password: PASSWORD } })).json()).access_token;
  const headers = { Authorization: `Bearer ${token}` };
  for (const [i, url] of twins.entries()) {
    await start(url, `Twin ${i + 1}`);
    expect((await request.post(`${url}/api/flows`, { data: { id: 'press', name: 'Press' } })).ok()).toBeTruthy();
    const nodes = { d: { id: 'd', type: 'debug', name: 'Out', position: { x: 0, y: 0 }, config: {}, disabled: false } };
    expect((await request.put(`${url}/api/flows/press`, { data: { nodes, connections: [] } })).ok()).toBeTruthy();
    expect((await request.post(`${url}/api/flows/press/deploy`)).ok()).toBeTruthy();
    const { code } = await (await request.post(`${hub}/api/fleet/invitations`, { headers })).json();
    expect((await request.put(`${url}/api/hub`, { data: { url: hub, code } })).ok()).toBeTruthy();
    expect((await request.put(`${url}/api/hub/access`, { data: { log: false, debug: false, rollout: false, standby: true } })).ok()).toBeTruthy();
  }

  await page.goto(`${hub}/`);
  await page.getByTestId('login-username').fill('ada');
  await page.getByTestId('login-password').fill(PASSWORD);
  await page.getByRole('button', { name: 'Continue' }).click();
  const fleet = await openFleet(page);
  await fleet.getByRole('tab', { name: 'Standby' }).click();
  await fleet.getByRole('button', { name: 'New standby group' }).click();
  await fleet.getByLabel('Name', { exact: true }).fill('Hall 1');
  await expect(fleet.getByRole('checkbox', { name: 'Twin 2' })).toBeEnabled({ timeout: 20000 });
  await fleet.getByRole('checkbox', { name: 'Twin 1' }).check();
  await fleet.getByRole('checkbox', { name: 'Twin 2' }).check();
  await fleet.getByRole('button', { name: 'Create' }).click();
  const member = (name: string) => fleet.getByTestId('standby-member').filter({ hasText: name });
  await expect(member('Twin 1')).toHaveAttribute('data-state', 'active');
  await expect(member('Twin 2')).toHaveAttribute('data-state', 'reserve');

  const second = await (await browser.newContext()).newPage();
  await second.goto(`${twins[1]}/`);
  await expect(second.getByTestId('standby')).toHaveText('Reserve: the flows wait here');
  expect((await request.get(`${twins[1]}/api/active`)).status()).toBe(503);

  // A server that is shut down hands over at once, and stays the reserve.
  await stop(twins[0]);
  await expect(second.getByTestId('standby')).toHaveText('Active server');
  await expect(member('Twin 2')).toHaveAttribute('data-state', 'active');
  await start(twins[0], 'Twin 1');
  await expect(member('Twin 1')).toHaveAttribute('data-state', 'reserve');
  await fleet.getByRole('button', { name: 'Make Twin 1 active' }).click();
  await fleet.getByRole('button', { name: 'Really switch?' }).click();
  await expect(member('Twin 1')).toHaveAttribute('data-state', 'active');
  await expect(second.getByTestId('standby')).toHaveText('Reserve: the flows wait here');
  await expect.poll(async () => (await request.get(`${twins[0]}/api/active`)).status()).toBe(200);

  await fleet.getByRole('button', { name: 'Delete' }).click();
  await fleet.getByRole('button', { name: 'Really delete?' }).click();
  await expect(second.getByTestId('standby')).toHaveText('The flows are stopped here');
});
