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
});
