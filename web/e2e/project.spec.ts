import { test, expect, type APIRequestContext, type Page } from '@playwright/test';

/** The project mode against the real server: branches, a merge with a conflict, undoing a version. */

const FLOW = 'project-a';
const RUNNING = 'project-b';

const fn = (id: string, name: string, code: string, x: number) => ({ id, type: 'function', name, position: { x, y: 100 }, config: { code }, disabled: false });

async function save(request: APIRequestContext, code: string, name = 'Keeper') {
  const nodes = { 'pa-calc': fn('pa-calc', 'Calc', code, 100), 'pa-keep': fn('pa-keep', name, 'return msg;', 400) };
  expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes } })).ok()).toBeTruthy();
}
const version = async (request: APIRequestContext, message: string) => expect((await request.post('/api/project/versions', { data: { message } })).status()).toBe(201);
const codeOf = async (request: APIRequestContext) => (await (await request.get(`/api/flows/${FLOW}`)).json()).nodes['pa-calc'].config.code;

async function openProject(page: Page) {
  await page.getByTestId('project-status').click();
  return page.getByTestId('project-dialog');
}

async function chooseBranch(page: Page, name: string) {
  await page.getByTestId('project-branch').click();
  await page.getByTestId('project-branches').getByRole('button', { name, exact: true }).click();
}

test.describe('project', () => {
  let main = '';

  test.beforeEach(async ({ request }) => {
    await request.delete(`/api/flows/${FLOW}`);
    expect((await request.post('/api/flows', { data: { id: FLOW, name: 'Project A' } })).ok()).toBeTruthy();
    await save(request, 'const a = 1;\nreturn msg;');
    // An earlier test may have left the same state.
    expect([201, 409]).toContain((await request.post('/api/project/versions', { data: { message: 'start' } })).status());
    main = (await (await request.get('/api/project')).json()).branch;
  });

  test.afterEach(async ({ request }) => {
    const { changes } = await (await request.get('/api/project')).json();
    if (changes > 0) await request.post('/api/project/versions', { data: { message: 'after the test' } });
    await request.post('/api/project/switch', { data: { name: main } });
    await request.delete('/api/project/branches/e2e/test?force=1');
    for (const id of [FLOW, RUNNING]) await request.delete(`/api/flows/${id}`);
  });

  test('a branch is created, edited, left and merged with a conflict', async ({ page, request }) => {
    await page.goto(`/flow/${FLOW}`);
    await expect(page.getByTestId('project-status')).toContainText(main);
    const dialog = await openProject(page);
    await page.getByTestId('project-branch').click();
    await page.getByLabel('New branch').fill('e2e/test');
    await page.getByLabel('New branch').press('Enter');
    await expect(page.getByTestId('project-branch')).toHaveText('e2e/test');

    // Changed here, and left with the change saved on the way.
    await save(request, 'const a = 2;\nreturn msg;', 'Renamed');
    await chooseBranch(page, main);
    const leave = page.getByTestId('project-leave');
    await leave.getByLabel('What changed?').fill('two');
    await leave.getByRole('button', { name: 'Save and continue' }).click();
    await expect(page.getByTestId('project-branch')).toHaveText(main);
    expect(await codeOf(request)).toContain('a = 1');

    await save(request, 'const a = 3;\nreturn msg;');
    await version(request, 'three');

    // Called off, nothing happens.
    await page.getByTestId('project-branch').click();
    await page.getByRole('button', { name: `Merge "e2e/test" into "${main}"` }).click();
    const merge = page.getByTestId('project-merge');
    const conflict = merge.getByTestId('conflict');
    await expect(conflict).toHaveCount(1);
    await expect(conflict).toContainText('Calc');
    await expect(merge.getByTestId('project-merge-done')).toBeDisabled();
    await merge.getByRole('button', { name: 'Cancel' }).click();
    expect(await codeOf(request)).toContain('a = 3');

    await page.getByTestId('project-branch').click();
    await page.getByRole('button', { name: `Merge "e2e/test" into "${main}"` }).click();
    await conflict.getByTestId('hunk-theirs').click();
    await merge.getByTestId('project-merge-done').click();
    await expect(dialog.getByTestId('version').first()).toContainText('Merged "e2e/test"');
    expect(await codeOf(request)).toContain('a = 2');

    await dialog.getByRole('button', { name: 'Close' }).click();
    await expect(page.locator('.react-flow__node[data-id="pa-keep"]')).toContainText('Renamed');
  });

  test('code changed on both sides is merged line by line', async ({ page, request }) => {
    const code = (a: number, b: number, c: number) => `const a = ${a};\n// one\nconst b = ${b};\n// two\nconst c = ${c};\nreturn msg;`;
    await save(request, code(1, 1, 1));
    await version(request, 'start');
    await request.post('/api/project/branches', { data: { name: 'e2e/test' } });
    await save(request, code(1, 2, 2));
    await version(request, 'theirs');
    await request.post('/api/project/switch', { data: { name: main } });
    await save(request, code(3, 3, 1));
    await version(request, 'ours');

    await page.goto(`/flow/${FLOW}`);
    await openProject(page);
    await page.getByTestId('project-branch').click();
    await page.getByRole('button', { name: `Merge "e2e/test" into "${main}"` }).click();
    const merge = page.getByTestId('project-merge');
    // Only the line both changed is asked about.
    await expect(merge.getByTestId('hunk-ours')).toHaveCount(1);
    await expect(merge.getByTestId('hunk-ours')).toContainText('const b = 3;');
    await merge.getByTestId('hunk-both').click();
    await merge.getByTestId('project-merge-done').click();
    await expect(merge).toBeHidden();
    expect(await codeOf(request)).toBe('const a = 3;\n// one\nconst b = 3;\nconst b = 2;\n// two\nconst c = 2;\nreturn msg;');
  });

  test('a version is reverted', async ({ page, request }) => {
    await save(request, 'const a = 9;\nreturn msg;');
    await version(request, 'nine');
    await page.goto(`/flow/${FLOW}`);
    await openProject(page);
    await page.getByRole('button', { name: 'Actions for "nine"' }).click();
    await page.getByRole('menuitem', { name: 'Revert' }).click();
    await expect(page.getByTestId('project-merge').getByTestId('version-item')).toContainText('Project A');
    await page.getByTestId('project-merge-done').click();
    await expect(page.getByTestId('version').first()).toContainText('Reverted: nine');
    expect(await codeOf(request)).toContain('a = 1');
  });

  test('a switch names the running flow it stops and leaves its page', async ({ page, request }) => {
    expect((await request.post('/api/project/branches', { data: { name: 'e2e/test' } })).status()).toBe(201);
    expect((await request.post('/api/flows', { data: { id: RUNNING, name: 'Project B' } })).ok()).toBeTruthy();
    expect((await request.put(`/api/flows/${RUNNING}`, { data: { nodes: { 'pb-in': { id: 'pb-in', type: 'inject', name: 'In', position: { x: 100, y: 100 }, config: { repeat: 'none' }, disabled: false } } } })).ok()).toBeTruthy();
    await version(request, 'with B');
    expect((await request.post(`/api/flows/${RUNNING}/deploy`)).ok()).toBeTruthy();

    await page.goto(`/flow/${RUNNING}`);
    await openProject(page);
    await chooseBranch(page, main);
    await expect(page.getByTestId('project-stops')).toContainText('"Project B" is running and will be stopped');
    await page.getByTestId('project-leave').getByRole('button', { name: 'Continue' }).click();
    await expect(page.getByTestId('project-branch')).toHaveText(main);
    await expect(page).not.toHaveURL(new RegExp(RUNNING));
    expect((await request.get(`/api/flows/${RUNNING}`)).status()).toBe(404);
  });
});
