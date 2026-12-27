import { test, expect, type APIRequestContext, type Page } from '@playwright/test';

/** Search, config nodes, context, schedule preview, changes and library against the real server. */

const node = (id: string, type: string, name: string, config: object, x = 100, y = 100) => ({ id, type, name, position: { x, y }, config, disabled: false });

async function seed(request: APIRequestContext, id: string, name: string, nodes: ReturnType<typeof node>[]) {
  await request.delete(`/api/flows/${id}`).catch(() => undefined);
  expect((await request.post('/api/flows', { data: { id, name } })).ok()).toBeTruthy();
  const saved = await request.put(`/api/flows/${id}`, { data: { nodes: Object.fromEntries(nodes.map((n) => [n.id, n])) } });
  expect(saved.ok()).toBeTruthy();
}

const tab = (page: Page, name: string) => page.getByRole('button', { name, exact: true }).click();
const canvasNode = (page: Page, id: string) => page.locator(`.react-flow__node[data-id="${id}"]`);

test.describe('editor tools', () => {
  test.beforeEach(async ({ request }) => {
    await seed(request, 'tools-a', 'Tools A', [
      node('ta-inject', 'inject', 'Morning', { repeat: 'none' }),
      node('ta-fn', 'function', 'Counter', { code: "global.set('toolsCount', 5); return msg;" }, 400),
    ]);
    await seed(request, 'tools-b', 'Tools B', [
      node('tb-far', 'function', 'Far away', { code: 'return needleInTheHaystack;' }, 9000, 7000),
      node('tb-tls', 'tls-config', 'Idle certs', {}, 100, 300),
    ]);
  });
  test.afterEach(async ({ request }) => {
    for (const id of ['tools-a', 'tools-b']) await request.delete(`/api/flows/${id}`);
  });

  test('a buffer is shown byte by byte', async ({ page, request }) => {
    const code = "msg.payload = {raw: Buffer.concat([Buffer.from([0x02, 0xff]), Buffer.from('Temp')])}; global.set('toolsRaw', msg.payload.raw); return msg;";
    const nodes = {
      go: node('go', 'inject', 'Go', { injectOnce: true, payload: { payload: 1 } }),
      frame: node('frame', 'function', 'Frame', { code }, 300),
      out: node('out', 'debug', 'Out', {}, 500),
    };
    const wire = (id: string, sourceNode: string, sourcePort: string, targetNode: string) => ({ id, sourceNode, sourcePort, targetNode, targetPort: 'input' });
    expect((await request.put('/api/flows/tools-a', { data: { nodes, connections: [wire('1', 'go', 'output', 'frame'), wire('2', 'frame', '0', 'out')] } })).ok()).toBeTruthy();
    expect((await request.post('/api/flows/tools-a/deploy')).ok()).toBeTruthy();
    await page.goto('/flow/tools-a');
    await page.getByTestId('sidebar-tab-debug').click();
    const entry = page.getByTestId('debug-message').first();
    await entry.getByText('Buffer(6)').click();
    await expect(entry.getByTestId('hex-dump')).toContainText('02 ff 54 65 6d 70');
    await expect(entry.getByTestId('hex-dump')).toContainText('..Temp');
    await page.getByTestId('sidebar-tab-context').click();
    await expect(page.getByTestId('context-entry').filter({ hasText: 'toolsRaw' })).toContainText('02 ff 54 65 6d 70');
  });

  test('a telegram becomes named values', async ({ page, request }) => {
    const nodes = {
      go: node('go', 'inject', 'Go', { injectOnce: true, payload: { payload: 1 } }),
      frame: node('frame', 'function', 'Frame', { code: "msg.payload = Buffer.from('0200d781', 'hex'); return msg;" }, 300),
      parse: node('parse', 'buffer parser', 'Parse', { fields: [{ type: 'fixed', value: '02' }, { name: 'temperature', type: 'int16' }] }, 500),
      out: node('out', 'debug', 'Out', {}, 700),
    };
    const wire = (id: string, sourceNode: string, sourcePort: string, targetNode: string) => ({ id, sourceNode, sourcePort, targetNode, targetPort: 'input' });
    const connections = [wire('1', 'go', 'output', 'frame'), wire('2', 'frame', '0', 'parse'), wire('3', 'parse', 'output', 'out')];
    expect((await request.put('/api/flows/tools-a', { data: { nodes, connections } })).ok()).toBeTruthy();
    await page.goto('/flow/tools-a');
    await canvasNode(page, 'parse').dblclick();
    const tray = page.getByTestId('node-config');
    await tray.getByRole('spinbutton', { name: 'Factor' }).fill('0.1');
    await tray.getByRole('button', { name: 'Add' }).click();
    await tray.getByLabel('Name', { exact: true }).last().fill('alarm');
    await tray.getByRole('combobox', { name: 'Type' }).last().selectOption('bits');
    await tray.getByRole('spinbutton', { name: 'First bit (0 = lowest)' }).fill('7');
    await tray.getByRole('button', { name: 'Done' }).click();
    await expect(tray).toBeHidden();
    await expect.poll(async () => (await (await request.get('/api/flows/tools-a')).json()).nodes.parse.config.fields.length).toBe(3);
    expect((await request.post('/api/flows/tools-a/deploy')).ok()).toBeTruthy();
    await page.getByTestId('sidebar-tab-debug').click();
    const entry = page.getByTestId('debug-message').first();
    await expect(entry).toContainText('21.5');
    await expect(entry).toContainText('alarm');
    await expect(entry).toContainText('true');
  });

  test('search opens the other flow with the node in view', async ({ page }) => {
    await page.goto('/flow/tools-a');
    await expect(canvasNode(page, 'ta-fn')).toBeVisible();
    await page.keyboard.press('Control+Shift+F');
    await page.getByTestId('search-input').fill('needleinthe');
    await page.getByTestId('search-hit').click();
    await expect(page).toHaveURL(/\/flow\/tools-b$/);
    await expect(canvasNode(page, 'tb-far')).toBeInViewport();
    await expect(canvasNode(page, 'tb-far')).toHaveClass(/selected/);
  });

  test('config nodes open in their flow and unused ones can be deleted', async ({ page, request }) => {
    await page.goto('/flow/tools-a');
    await tab(page, 'Config nodes');
    await page.getByTestId('config-node').getByText('Idle certs').click();
    await expect(page).toHaveURL(/\/flow\/tools-b$/);
    await expect(page.getByTestId('node-config')).toBeVisible();
    await page.getByTestId('node-config').getByRole('button', { name: 'Cancel' }).click();
    await page.getByRole('button', { name: 'Delete Idle certs' }).click();
    await expect(page.getByTestId('config-node').getByText('Idle certs')).toBeHidden();
    const saved = await (await request.get('/api/flows/tools-b')).json();
    expect(Object.keys(saved.nodes)).toEqual(['tb-far']);
  });

  test('the inject tray previews a schedule and refuses a bad cron expression', async ({ page }) => {
    await page.goto('/flow/tools-a');
    await canvasNode(page, 'ta-inject').getByText('Morning').dblclick();
    await page.locator('#repeat').selectOption('time');
    await page.locator('#at').fill('07:30');
    await expect(page.getByTestId('schedule-preview').locator('li')).toHaveCount(5);
    await page.locator('#repeat').selectOption('cron');
    await page.locator('#crontab').fill('99 * * * *');
    await expect(page.getByTestId('schedule-error')).toBeVisible();
    await expect(page.getByTestId('config-done')).toBeDisabled();
  });

  test('the context tab shows and deletes values, changes list what a deploy would do', async ({ page, request }) => {
    await request.put('/api/flows/tools-a', {
      data: {
        nodes: {
          'ta-inject': node('ta-inject', 'inject', 'Morning', { injectOnce: true }),
          'ta-fn': node('ta-fn', 'function', 'Counter', { code: "global.set('toolsCount', 5); return msg;" }, 400),
        },
        connections: [{ id: 'w', sourceNode: 'ta-inject', sourcePort: 'output', targetNode: 'ta-fn', targetPort: 'input' }],
      },
    });
    expect((await request.post('/api/flows/tools-a/deploy')).ok()).toBeTruthy();
    await expect.poll(async () => (await (await request.get('/context/global/toolsCount')).json()).msg).toBe('5');

    await page.goto('/flow/tools-a');
    await tab(page, 'Context');
    const entry = page.getByTestId('context-global').getByTestId('context-entry').filter({ hasText: 'toolsCount' });
    await expect(entry).toContainText('5');
    page.on('dialog', (dialog) => void dialog.accept());
    await entry.hover();
    await entry.getByRole('button').click();
    await expect(entry).toBeHidden();

    await canvasNode(page, 'ta-fn').getByText('Counter').dblclick();
    await page.locator('#node-name').fill('Renamed');
    await page.getByTestId('config-done').click();
    await page.getByTestId('deploy-options').click();
    await page.getByRole('menuitem', { name: 'Show changes…' }).click();
    const rows = page.getByTestId('diff-node');
    await expect(rows).toHaveCount(1);
    await expect(rows).toContainText('Counter → Renamed');
    await page.getByTestId('changes-dialog').getByRole('button', { name: 'Deploy' }).click();
    await expect(page.getByTestId('changes-dialog')).toBeHidden();
  });

  test('a node saved to the library can be inserted into another flow', async ({ page }) => {
    page.on('dialog', (dialog) => void dialog.accept(dialog.type() === 'prompt' ? 'e2e/counter' : undefined));
    await page.goto('/flow/tools-a');
    await canvasNode(page, 'ta-fn').click({ button: 'right' });
    await page.getByTestId('context-save-library').click();
    await expect(page.getByText('Saved "e2e/counter" to the library')).toBeVisible();

    await page.getByRole('tab', { name: 'Tools B' }).click();
    await expect(canvasNode(page, 'tb-far')).toHaveCount(1);
    await page.getByRole('button', { name: 'Main menu' }).click();
    await page.getByRole('menuitem', { name: 'Library…' }).click();
    await page.getByTestId('library-entry').filter({ hasText: 'e2e/counter' }).click();
    await expect(page.locator('.react-flow__node').filter({ hasText: 'Counter' })).toBeInViewport();
  });

  test('a flow goes back to an earlier deploy, and what never ran is kept', async ({ page, request }) => {
    const save = async (name: string) =>
      expect((await request.put('/api/flows/tools-a', { data: { nodes: { 'ta-fn': node('ta-fn', 'function', name, { code: 'return msg;' }) } } })).ok()).toBeTruthy();
    const names = async (path: string) => {
      const body = await (await request.get(path)).json();
      return (body.flow ?? body).nodes['ta-fn'].name;
    };
    for (const name of ['First', 'Second']) {
      await save(name);
      expect((await request.post('/api/flows/tools-a/deploy')).ok()).toBeTruthy();
    }
    await save('Never ran');

    await page.goto('/flow/tools-a');
    await page.getByTestId('deploy-options').click();
    await page.getByRole('menuitem', { name: 'Earlier deploys' }).click();
    const dialog = page.getByTestId('deploys-dialog');
    await expect(dialog.getByTestId('deploy-entry')).toHaveCount(2);
    await expect(dialog.getByTestId('deploy-entry').first()).toContainText('running');
    await expect(dialog.getByText('First', { exact: false }).first()).toBeVisible();
    await dialog.getByRole('button', { name: 'Go back to this state' }).click();
    await expect(dialog).toBeHidden();
    await expect(canvasNode(page, 'ta-fn')).toContainText('First');
    expect(await names('/api/flows/tools-a/deployed')).toBe('First');

    await page.getByTestId('deploy-options').click();
    await page.getByRole('menuitem', { name: 'Earlier deploys' }).click();
    await dialog.getByTestId('deploy-entry').filter({ hasText: 'Changes that never ran' }).click();
    await dialog.getByRole('button', { name: 'Use as draft' }).click();
    await expect(canvasNode(page, 'ta-fn')).toContainText('Never ran');
    expect(await names('/api/flows/tools-a')).toBe('Never ran');
    expect(await names('/api/flows/tools-a/deployed')).toBe('First');
  });

  test('a saved version brings a flow back', async ({ page, request }) => {
    page.on('dialog', (dialog) => void dialog.accept());
    await page.goto('/flow/tools-a');
    await page.getByRole('button', { name: 'Main menu' }).click();
    await page.getByRole('menuitem', { name: 'Project…' }).click();
    const dialog = page.getByTestId('project-dialog');
    await dialog.getByLabel('What changed?').fill('before the rename');
    await dialog.getByRole('button', { name: 'Save version' }).click();
    await expect(dialog.getByTestId('version').first()).toContainText('before the rename');
    await dialog.getByRole('button', { name: 'Close' }).click();

    await canvasNode(page, 'ta-fn').getByText('Counter').dblclick();
    await page.locator('#node-name').fill('Renamed');
    await page.getByTestId('config-done').click();
    await page.getByRole('button', { name: 'Main menu' }).click();
    await page.getByRole('menuitem', { name: 'Project…' }).click();
    const item = dialog.getByTestId('version-item').filter({ hasText: 'Tools A' });
    // A single change is open already.
    const expand = async () => {
      const row = item.getByRole('button', { name: 'Tools A' });
      if ((await row.getAttribute('aria-expanded')) === 'false') await row.click();
    };
    await expand();
    await expect(item).toContainText('Counter → Renamed');
    await item.getByRole('button', { name: 'Restore' }).click();
    // The renamed state became a version first, so the way back shows now.
    await expect(dialog.getByTestId('version').first()).toContainText('Before restoring "Tools A"');
    await expect(page.getByText('Restored "Tools A"')).toBeVisible();
    await expand();
    await expect(item).toContainText('Renamed → Counter');
    await dialog.getByRole('button', { name: 'Close' }).click();
    await expect(canvasNode(page, 'ta-fn')).toContainText('Counter');
    expect((await (await request.get('/api/flows/tools-a')).json()).nodes['ta-fn'].name).toBe('Counter');
  });
});

test.describe('config nodes of all flows', () => {
  const ids = ['shared-a', 'shared-b'];
  const askNode = (id: string, tls: string) => node(id, 'http request', 'Ask', { url: { type: 'str', value: 'https://127.0.0.1:9' }, tls }, 100);
  const clean = async (request: APIRequestContext) => {
    for (const id of ids) await request.delete(`/api/flows/${id}`);
    await request.put('/api/flows/_shared', { data: { nodes: {} } });
    await request.post('/api/flows/_shared/deploy');
  };

  test.beforeEach(async ({ request }) => {
    await clean(request);
    await seed(request, 'shared-a', 'Shared A', [askNode('sa-req', 'sa-tls'), node('sa-tls', 'tls-config', 'Plant certs', {}, 100, 300)]);
    await seed(request, 'shared-b', 'Shared B', [askNode('sb-req', '')]);
  });
  test.afterEach(({ request }) => clean(request));

  test('a config node moves to all flows, is used by another one and deployed for both', async ({ page, request }) => {
    await page.goto('/flow/shared-a');
    await canvasNode(page, 'sa-tls').getByText('Plant certs').dblclick();
    await page.locator('#node-scope').selectOption('shared');
    await page.getByTestId('config-done').click();
    await expect(canvasNode(page, 'sa-tls')).toBeHidden();
    expect(Object.keys((await (await request.get('/api/flows/_shared')).json()).nodes)).toEqual(['sa-tls']);

    await page.getByRole('tab', { name: 'Shared B' }).click();
    await canvasNode(page, 'sb-req').getByText('Ask').dblclick();
    await page.getByTestId('node-select-tls').selectOption('sa-tls');
    await page.getByTestId('config-done').click();
    await page.getByTestId('deploy-button').click();
    await expect.poll(async () => (await (await request.get('/api/flows/shared-b')).json()).status).toBe('running');

    await tab(page, 'Config nodes');
    const row = page.getByTestId('config-node').filter({ hasText: 'Plant certs' });
    await expect(row).toContainText('2 nodes in 2 flows');
    await expect(page.getByTestId('deploy-shared')).toBeHidden(); // the deploy of the flow took it along

    await row.getByText('Plant certs').click();
    await page.locator('#node-name').fill('Plant certs 2');
    await page.getByTestId('config-done').click();
    await expect(page.getByTestId('config-node')).toContainText(['Plant certs 2']);
    await expect(page.getByTestId('config-node').first()).toContainText('not deployed');
    await page.getByTestId('deploy-shared').click();
    await expect(page.getByTestId('deploy-shared')).toBeHidden();
    const deployed = await (await request.get('/api/flows/_shared/deployed')).json();
    expect(deployed.flow.nodes['sa-tls'].name).toBe('Plant certs 2');
  });
});

test.describe('parameters of the server', () => {
  const clean = async (request: APIRequestContext) => {
    await request.delete('/api/flows/par-a');
    const { revision } = await (await request.get('/api/parameters')).json();
    expect((await request.put('/api/parameters', { data: { revision, parameters: [] } })).ok()).toBeTruthy();
  };
  test.beforeEach(({ request }) => clean(request));
  test.afterEach(({ request }) => clean(request));

  test('a node takes a value from a parameter; a new value counts after a restart', async ({ page, request }) => {
    const every = { repeat: 'interval', interval: 1, payload: { payload: 1 } };
    const nodes = {
      go: node('go', 'inject', 'Go', every),
      word: node('word', 'template', 'Word', { template: 'first', field: 'payload' }, 300),
      out: node('out', 'debug', 'Out', {}, 500),
    };
    const wire = (id: string, sourceNode: string, sourcePort: string, targetNode: string) => ({ id, sourceNode, sourcePort, targetNode, targetPort: 'input' });
    await seed(request, 'par-a', 'Parameters A', []);
    expect((await request.put('/api/flows/par-a', { data: { nodes, connections: [wire('1', 'go', 'output', 'word'), wire('2', 'word', 'output', 'out')] } })).ok()).toBeTruthy();
    await page.goto('/flow/par-a');
    await canvasNode(page, 'go').getByText('Go').dblclick();
    const tray = page.getByTestId('node-config');
    const interval = tray.getByTestId('field-interval');
    await interval.hover();
    await interval.getByRole('button', { name: /from a parameter/ }).click();
    await interval.getByRole('combobox').fill('CYCLE');
    await page.getByTestId('config-done').click();

    const open = async () => {
      await page.getByRole('button', { name: 'Main menu' }).click();
      await page.getByRole('menuitem', { name: 'Parameters…' }).click();
    };
    const dialog = page.getByTestId('parameters-dialog');
    await expect.poll(async () => (await (await request.get('/api/parameters')).json()).missing.length).toBe(1);
    await open();
    await expect(dialog.getByTestId('parameters-missing')).toContainText('Parameters A');
    await dialog.getByRole('button', { name: 'Set CYCLE' }).click();
    await dialog.getByLabel('Kind of CYCLE').selectOption('number');
    await dialog.getByLabel('Value of CYCLE').last().fill('2');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog.getByTestId('parameter-row')).toContainText('Used in: Parameters A');
    expect((await request.post('/api/flows/par-a/deploy')).ok()).toBeTruthy();

    await dialog.getByLabel('Value of CYCLE').last().fill('1');
    await dialog.getByRole('button', { name: 'Save' }).click();
    await expect(dialog.getByTestId('parameters-outdated')).toContainText('Parameters A');
    await dialog.getByRole('button', { name: 'Restart them' }).click();
    await expect(dialog.getByTestId('parameters-outdated')).toBeHidden();
    const saved = await (await request.get('/api/flows/par-a')).json();
    expect(saved.nodes.go.config.interval).toBe('${CYCLE}');
    expect(saved.status).toBe('running');
  });
});
