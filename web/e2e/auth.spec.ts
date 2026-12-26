import { test, expect } from '@playwright/test';

/**
 * Users against a real server started with e2e/fixtures/users.yaml
 * (playwright.config.ts starts it next to the main one): the editor asks
 * for user name and password, a wrong password is refused, the admin gets
 * in and can sign out, and a viewer may read but not write.
 */

const port = Number(process.env.GO_RED_E2E_PORT || 8081);
const base = `http://localhost:${Number(process.env.GO_RED_E2E_USERS_PORT || port + 1)}`;
const PASSWORD = 'e2e-password';

test.describe('users', () => {
  test('the editor signs in with user name and password and signs out again', async ({ page }) => {
    await page.goto(`${base}/`);
    const username = page.getByTestId('login-username');
    await expect(username).toBeVisible();

    await username.fill('admin');
    await page.getByTestId('login-password').fill('wrong');
    await page.getByRole('button', { name: 'Continue' }).click();
    await expect(page.getByTestId('login-error')).toBeVisible();

    await page.getByTestId('login-password').fill(PASSWORD);
    await page.getByRole('button', { name: 'Continue' }).click();
    await expect(page.getByTestId('token-prompt')).toBeHidden();
    await expect(page.getByTestId('app-header')).toBeVisible();

    await page.getByRole('button', { name: 'Main menu' }).click();
    await expect(page.getByText('Signed in as admin')).toBeVisible();
    await page.getByRole('menuitem', { name: 'Sign out' }).click();
    await expect(page.getByTestId('login-username')).toBeVisible();
  });

  test('a viewer reads but cannot change anything', async ({ request }) => {
    expect((await request.get(`${base}/api/flows`)).status()).toBe(401);
    const login = await request.post(`${base}/auth/token`, {
      form: { client_id: 'node-red-admin', grant_type: 'password', scope: '*', username: 'viewer', password: PASSWORD },
    });
    expect(login.ok()).toBeTruthy();
    const { access_token: token } = await login.json();
    const headers = { Authorization: `Bearer ${token}` };
    expect((await request.get(`${base}/api/flows`, { headers })).ok()).toBeTruthy();
    expect((await request.post(`${base}/api/flows`, { headers, data: { name: 'nope' } })).status()).toBe(403);
  });

  test('a dashboard user only gets to the dashboard', async ({ page }) => {
    await page.goto(`${base}/`);
    await page.getByTestId('login-username').fill('family');
    await page.getByTestId('login-password').fill(PASSWORD);
    await page.getByRole('button', { name: 'Continue' }).click();
    await expect(page).toHaveURL(`${base}/d/home`);
    await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
    await expect(page.getByText('Open editor')).toHaveCount(0);
    await expect(page.getByTestId('dashboard-edit')).toHaveCount(0);
  });

  test('a tablet is paired with a code, operates, and is revoked', async ({ page, browser, request }) => {
    const login = await request.post(`${base}/auth/token`, { form: { client_id: 'node-red-admin', grant_type: 'password', scope: '*', username: 'admin', password: PASSWORD } });
    const headers = { Authorization: `Bearer ${(await login.json()).access_token}` };
    const node = (id: string, type: string, x: number, config: object) => ({ id, type, name: id, position: { x, y: 100 }, config, disabled: false });
    expect((await request.post(`${base}/api/points`, { headers, data: { path: 'hall/light', name: 'Hall light', control: { kind: 'switch' } } })).ok()).toBeTruthy();
    const { id } = await (await request.post(`${base}/api/flows`, { headers, data: { name: 'Light' } })).json();
    const flow = {
      nodes: { take: node('take', 'command', 100, { path: 'hall/light' }), report: node('report', 'point', 400, { path: 'hall/light' }) },
      connections: [{ id: 'c', sourceNode: 'take', sourcePort: 'output', targetNode: 'report', targetPort: 'input' }],
    };
    expect((await request.put(`${base}/api/flows/${id}`, { headers, data: flow })).ok()).toBeTruthy();
    expect((await request.post(`${base}/api/flows/${id}/deploy`, { headers })).ok()).toBeTruthy();
    expect((await request.post(`${base}/api/dashboards/home/tiles`, { headers, data: { point: 'hall/light', section: 'Hall' } })).ok()).toBeTruthy();

    const wall = await browser.newContext({ viewport: { width: 1024, height: 768 } });
    const tablet = await wall.newPage();
    await tablet.goto(`${base}/d/home`);
    await tablet.getByTestId('login-pair').click();
    const code = tablet.getByTestId('pairing-code');
    await expect(code).toHaveText(/^\w{3}-\w{3}$/);

    await page.goto(`${base}/`);
    await page.getByTestId('login-username').fill('admin');
    await page.getByTestId('login-password').fill(PASSWORD);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByRole('button', { name: 'Main menu' }).click();
    await page.getByRole('menuitem', { name: 'Devices…' }).click();
    await page.getByRole('button', { name: 'Pair a device' }).click();
    await page.getByLabel('Code on the device').fill((await code.textContent())!);
    await page.getByTestId('device-form').getByLabel('Name').fill('Wall');
    await page.getByTestId('device-form').getByRole('combobox').first().selectOption('operate');
    await page.getByRole('button', { name: 'Approve' }).click();
    await expect(page.getByTestId('devices-dialog')).toContainText('View and operate');

    await tablet.bringToFront();
    const light = tablet.getByRole('switch', { name: 'Hall light' });
    await light.click();
    await expect(light).toHaveAttribute('aria-checked', 'true');
    expect(tablet.url()).toBe(`${base}/d/home`);
    await tablet.getByRole('button', { name: 'Hall light' }).click();
    await expect(tablet.getByTestId('command-log')).toContainText('On, Wall');
    await expect(tablet.getByTestId('command-log')).toContainText('confirmed');

    await page.bringToFront();
    await page.getByRole('button', { name: 'Revoke Wall' }).click();
    await page.getByRole('button', { name: 'Really revoke?' }).click();
    await expect(page.getByRole('button', { name: 'Revoke Wall' })).toHaveCount(0);
    // The open connection ends too, without a reload.
    await tablet.bringToFront();
    await expect(tablet.getByTestId('token-prompt')).toBeVisible({ timeout: 25_000 });
    await wall.close();

    // The audit log knows all of it.
    await page.bringToFront();
    await page.getByTestId('devices-dialog').getByRole('button', { name: 'Close' }).click();
    await page.getByRole('button', { name: 'Main menu' }).click();
    await page.getByRole('menuitem', { name: 'Audit log…' }).click();
    const log = page.getByTestId('audit-dialog');
    await expect(log).toContainText('admin · Revoked the device Wall');
    await expect(log).toContainText('Wall · Operated hall/light');
    await log.getByLabel('Area').selectOption('flow');
    await expect(log.getByTestId('audit-entry').filter({ hasText: 'Wall' })).toHaveCount(0);
    await expect(log).toContainText('admin · Deployed the flow Light');
  });
});
