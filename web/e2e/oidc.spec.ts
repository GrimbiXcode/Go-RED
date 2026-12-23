import { test, expect, type Page } from '@playwright/test';
import { OIDC_ISSUER, OIDC_SERVER_URL as base, startOidcProvider, type FakeProvider } from './oidcProvider';

/**
 * Sign-in through an OpenID Connect provider (e2e/oidcProvider.ts) against a
 * real server that playwright.config.ts sets up for it: there and back, what
 * the rules give, signing out on both sides, and that edits survive it.
 */

let provider: FakeProvider;

test.beforeAll(async () => {
  provider = await startOidcProvider();
});

test.afterAll(async () => {
  await provider?.close();
});

async function signIn(page: Page, user: 'ada' | 'finn' | 'eve') {
  await page.getByRole('button', { name: 'Sign in with Test ID' }).click();
  await page.waitForURL(`${OIDC_ISSUER}/authorize?**`);
  await page.getByTestId(`idp-user-${user}`).click();
}

const token = (page: Page) => page.evaluate(() => localStorage.getItem('go-red.token'));

test('an administrator signs in, keeps unsaved edits when the login ends, and signs out on both sides', async ({ page, context }) => {
  await page.goto(`${base}/?from=e2e`);
  await signIn(page, 'ada');
  await expect(page.getByTestId('app-header')).toBeVisible();
  await expect.poll(() => token(page)).toBeTruthy();
  expect(page.url()).not.toContain('signed-in');
  expect((await context.cookies(`${base}/auth/oidc/token`)).filter(({ name }) => name.startsWith('gored'))).toEqual([]);

  const headers = { Authorization: `Bearer ${await token(page)}` };
  const { id } = await (await page.request.post(`${base}/api/flows`, { headers, data: { name: 'Kept' } })).json();
  await page.goto(`${base}/flow/${id}`);
  await expect(page.getByTestId('palette-node-inject')).toBeVisible();
  await expect(page.locator('.react-flow')).toBeVisible();

  // The login ends; the edit made afterwards is refused, and still there later.
  expect((await page.request.post(`${base}/auth/revoke`, { headers, data: {} })).ok()).toBeTruthy();
  await page.getByTestId('palette-node-inject').click();
  await expect(page.locator('.react-flow__node')).toHaveCount(1);
  await page.getByTestId('login-provider').click();
  // The provider still knows the browser and does not ask.
  await page.waitForURL(`${base}/flow/${id}`);
  await expect(page.locator('.react-flow__node')).toHaveCount(1);
  const again = { Authorization: `Bearer ${await token(page)}` };
  await expect
    .poll(async () => Object.keys((await (await page.request.get(`${base}/api/flows/${id}`, { headers: again })).json()).nodes ?? {}).length)
    .toBe(1);

  await page.getByRole('button', { name: 'Main menu' }).click();
  await expect(page.getByText('Signed in as ada@example.com')).toBeVisible();
  await page.getByRole('menuitem', { name: 'Sign out' }).click();
  await expect(page.getByTestId('login-provider')).toBeVisible();
  expect(provider.logouts()).toBe(1);
  expect((await page.request.get(`${base}/api/flows`, { headers: again })).status()).toBe(401);
});

test('a dashboard user gets to the dashboard only, and a stranger nowhere', async ({ page }) => {
  await page.goto(`${base}/d/home`);
  await signIn(page, 'finn');
  await page.waitForURL(`${base}/d/home`);
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await expect(page.getByTestId('dashboard-edit')).toHaveCount(0);
  const headers = { Authorization: `Bearer ${await token(page)}` };
  expect((await page.request.get(`${base}/api/flows`, { headers })).status()).toBe(403);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByTestId('login-provider')).toBeVisible();

  await signIn(page, 'eve');
  await expect(page.getByText('Your account is not allowed to use this Go-RED server.')).toBeVisible();
  expect(await token(page)).toBeNull();
});
