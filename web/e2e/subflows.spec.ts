import { test, expect, type APIRequestContext, type Page } from '@playwright/test';

/**
 * Subflows and groups against the real server: turn a node into a
 * subflow, deploy the flow that places it and see its output, open the
 * subflow, and frame nodes in a group.
 */

const FLOW_ID = 'e2e-subflows';

async function seed(request: APIRequestContext) {
  await request.delete(`/api/flows/${FLOW_ID}`).catch(() => undefined);
  const flows: { id: string }[] = await (await request.get('/api/flows')).json();
  for (const flow of flows) await request.delete(`/api/flows/${flow.id}`);
  const subflows: { id: string }[] = await (await request.get('/api/subflows')).json();
  for (const sf of subflows) await request.delete(`/api/subflows/${sf.id}`);

  expect((await request.post('/api/flows', { data: { id: FLOW_ID, name: 'Subflows' } })).ok()).toBeTruthy();
  const nodes = {
    n1: { id: 'n1', type: 'inject', name: 'Tick', position: { x: 80, y: 120 }, config: { payload: { payload: 'tick' }, interval: 1000 }, disabled: false },
    n2: { id: 'n2', type: 'function', name: 'Mark', position: { x: 320, y: 120 }, config: { code: 'msg.payload = msg.payload + "-sub"; return msg;', useMsg: true }, disabled: false },
    n3: { id: 'n3', type: 'debug', name: 'Out', position: { x: 560, y: 120 }, config: {}, disabled: false },
  };
  const connections = [
    { id: 'c1', sourceNode: 'n1', sourcePort: 'output', targetNode: 'n2', targetPort: 'input' },
    { id: 'c2', sourceNode: 'n2', sourcePort: '0', targetNode: 'n3', targetPort: 'input' },
  ];
  expect((await request.put(`/api/flows/${FLOW_ID}`, { data: { nodes, connections } })).ok()).toBeTruthy();
}

async function waitForSaved(page: Page) {
  await expect(page.getByTestId('save-state')).toHaveAttribute('data-state', 'idle', { timeout: 10_000 });
}

test.describe('subflows and groups', () => {
  test.beforeEach(async ({ request }) => {
    await seed(request);
  });

  test('a node becomes a subflow instance that runs when the flow is deployed', async ({ page, request }) => {
    await page.goto(`/flow/${FLOW_ID}`);
    const fn = page.locator('.react-flow__node[data-id="n2"]');
    await expect(fn).toBeVisible();

    page.once('dialog', (dialog) => void dialog.accept('Marker'));
    await fn.click({ button: 'right' });
    await page.getByTestId('context-create-subflow').click();

    await expect(page.getByTestId('palette-node-subflow:' + (await firstSubflowId(request)))).toBeVisible();
    await expect(page.locator('.react-flow__node[data-id="n2"]')).toHaveCount(0);
    await waitForSaved(page);

    const flow = await (await request.get(`/api/flows/${FLOW_ID}`)).json();
    const instance = Object.values(flow.nodes as Record<string, { id: string; type: string }>).find((n) => n.type.startsWith('subflow:'));
    expect(instance).toBeTruthy();
    expect(flow.connections).toHaveLength(2);

    await page.getByTestId('deploy-button').click();
    await page.getByRole('button', { name: 'Debug', exact: true }).click();
    await expect(page.getByTestId('debug-message').first()).toContainText('tick-sub', { timeout: 10_000 });

    // Open the subflow from the instance: ports bar, inner node, no deploy.
    await page.locator(`.react-flow__node[data-id="${instance!.id}"]`).click({ button: 'right' });
    await page.getByTestId('context-edit-subflow').click();
    await expect(page).toHaveURL(/\/subflow\//);
    await expect(page.getByTestId('subflow-bar')).toBeVisible();
    await expect(page.getByTestId('subflow-name')).toHaveValue('Marker');
    await expect(page.getByTestId('subflow-outputs')).toHaveText('1');
    await expect(page.locator('.react-flow__node[data-id="n2"]')).toBeVisible();
    await expect(page.getByTestId('deploy-button')).toBeDisabled();

    await page.getByTestId('subflow-add-output').click();
    await expect(page.getByTestId('subflow-outputs')).toHaveText('2');
    await waitForSaved(page);
    const sf = await (await request.get(`/api/subflows/${await firstSubflowId(request)}`)).json();
    expect(sf.outputs).toHaveLength(2);

    await page.getByTestId('subflow-back').click();
    await expect(page).toHaveURL(new RegExp(`/flow/${FLOW_ID}$`));
  });

  test('nodes can be framed in a group with a name', async ({ page, request }) => {
    await page.goto(`/flow/${FLOW_ID}`);
    await page.locator('.react-flow__node[data-id="n1"]').click({ button: 'right' });
    await page.getByTestId('context-group').click();
    const tray = page.getByTestId('group-config');
    await expect(tray).toBeVisible();
    await tray.getByLabel('Name').fill('Sources');
    await page.getByTestId('group-config-done').click();

    await expect(page.locator('.react-flow__node[data-id^="group:"]')).toContainText('Sources');
    await waitForSaved(page);
    const flow = await (await request.get(`/api/flows/${FLOW_ID}`)).json();
    const groups = Object.values(flow.groups as Record<string, { name: string; nodes: string[] }>);
    expect(groups).toHaveLength(1);
    expect(groups[0]).toMatchObject({ name: 'Sources', nodes: ['n1'] });
  });
});

async function firstSubflowId(request: APIRequestContext): Promise<string> {
  const list: { id: string }[] = await (await request.get('/api/subflows')).json();
  expect(list.length).toBeGreaterThan(0);
  return list[0].id;
}
