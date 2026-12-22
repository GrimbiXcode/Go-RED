import { test, expect, type Page } from '@playwright/test';

/** Data points and the dashboard page against the real server. */

const FLOW = 'dash-flow';
const tile = (page: Page, name: string) => page.getByTestId('tile').filter({ has: page.getByRole('button', { name, exact: true }) });

test.describe('dashboard', () => {
  test.beforeEach(async ({ request }) => {
    await request.delete(`/api/flows/${FLOW}`).catch(() => undefined);
    expect((await request.post('/api/flows', { data: { id: FLOW, name: 'Living room' } })).ok()).toBeTruthy();
    const nodes = {
      tick: { id: 'tick', type: 'inject', name: 'Temperature', position: { x: 100, y: 100 }, config: { repeat: 'interval', interval: 1000, injectOnce: true, payload: { payload: 21.5 } }, disabled: false },
    };
    expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes } })).ok()).toBeTruthy();
    expect((await request.post(`/api/flows/${FLOW}/deploy`)).ok()).toBeTruthy();
  });
  test.afterEach(async ({ request }) => {
    const board = await (await request.get('/api/dashboards/home')).json();
    await request.put('/api/dashboards/home', { data: { name: '', revision: board.revision, sections: [] } });
    for (const point of await (await request.get('/api/points')).json()) await request.delete(`/api/points/${point.path}`);
    await request.delete(`/api/flows/${FLOW}`);
  });

  // The acceptance of phase D1 (docs/DASHBOARD_PLAN.md).
  test('from a running inject to its value on the dashboard in three clicks', async ({ page, request }) => {
    await page.goto(`/flow/${FLOW}`);
    const node = page.locator('.react-flow__node[data-id="tick"]');
    await expect(node).toBeVisible();
    const start = Date.now();
    await node.click({ button: 'right' });
    await page.getByRole('menuitem', { name: 'Show on dashboard' }).click();
    const opened = page.waitForEvent('popup');
    await page.getByTestId('toast-link').click();
    const dashboard = await opened;
    await expect(tile(dashboard, 'Temperature').getByTestId('tile-value')).toHaveText('21.5');
    expect(Date.now() - start).toBeLessThan(30_000);
    await expect(dashboard.getByRole('heading', { level: 1 })).toHaveText('All is well');
    await expect(dashboard.getByRole('heading', { level: 2 })).toHaveText('Living room');

    await page.bringToFront();
    // One undo takes the node and its wire away again.
    await expect(page.locator('.react-flow__edge')).toHaveCount(1);
    await page.locator('.react-flow__pane').click({ position: { x: 20, y: 20 } });
    await page.keyboard.press('Control+z');
    await expect(page.locator('.react-flow__edge')).toHaveCount(0);
    await expect(page.locator('.react-flow__node')).toHaveCount(1);
    await expect.poll(async () => Object.keys((await (await request.get(`/api/flows/${FLOW}`)).json()).nodes)).toEqual(['tick']);
  });

  test('settings of the point in the node dialog apply without a deploy; a stopped flow shows', async ({ page, context, request }) => {
    await page.goto(`/flow/${FLOW}`);
    await page.locator('.react-flow__node[data-id="tick"]').click({ button: 'right' });
    await page.getByRole('menuitem', { name: 'Show on dashboard' }).click();
    await expect(page.getByTestId('toast-link')).toBeVisible();
    const dashboard = await context.newPage();
    await dashboard.goto('/d/home');
    const temperature = tile(dashboard, 'Temperature');
    await expect(temperature).toHaveAttribute('data-tone', 'normal');

    await page.bringToFront();
    await page.locator('.react-flow__node').filter({ hasNot: page.locator('[data-id="tick"]') }).last().dblclick();
    await expect(page.getByTestId('point-current')).toContainText('21.5');
    await page.locator('#point-unit').fill('°C');
    await page.locator('#point-decimals').fill('0');
    await page.locator('#point-warnHigh').fill('20');
    await page.getByTestId('config-done').click();
    await expect(page.getByTestId('node-config')).toBeHidden();
    await expect(temperature).toHaveAttribute('data-tone', 'warning');
    await expect(temperature.getByTestId('tile-value')).toHaveText('22°C');
    await expect(temperature.getByTestId('tile-status')).toContainText('Warning: ≥ 20');
    await expect(dashboard.getByRole('heading', { level: 1 })).toHaveText('1 notice');

    expect((await request.post(`/api/flows/${FLOW}/undeploy`)).ok()).toBeTruthy();
    await expect(temperature).toHaveAttribute('data-tone', 'stale');
    await expect(temperature.getByTestId('tile-status')).toContainText('Source stopped');

    await dashboard.bringToFront();
    await temperature.getByRole('button').click();
    await expect(dashboard.getByTestId('tile-details')).toContainText('living-room/temperature');
    await dashboard.getByTestId('tile-details').getByRole('button', { name: 'Close' }).click();
    await dashboard.getByTestId('dashboard-edit').click();
    await dashboard.getByRole('button', { name: 'Remove Temperature' }).click();
    await dashboard.getByTestId('draft-publish').click();
    await expect(dashboard.getByRole('heading', { level: 1 })).toHaveText('Nothing here yet');
  });

  test('lost connection is stated and the page fits a phone', async ({ page, context, request }) => {
    for (const [path, name] of [['a/first', 'First'], ['a/second', 'A rather long name for a tile on a phone']]) {
      expect((await request.post('/api/points', { data: { path, name, kind: 'auto', limits: {} } })).ok()).toBeTruthy();
      expect((await request.post('/api/dashboards/home/tiles', { data: { point: path, section: 'Phone' } })).ok()).toBeTruthy();
    }
    await page.setViewportSize({ width: 360, height: 740 });
    await page.goto('/d/home');
    await expect(page.getByTestId('tile')).toHaveCount(2);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('2 values missing');
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
    await context.setOffline(true);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('No connection');
    await expect(tile(page, 'First')).toHaveAttribute('data-tone', 'offline');
    await context.setOffline(false);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('2 values missing');
  });

  // The acceptance of phase D2: wanted and actual value stay apart.
  test('a switch shows a new state only once the device confirms it, on every open page', async ({ page, context, request }) => {
    const device = (delay: number) => ({
      cmd: { id: 'cmd', type: 'command', name: 'Lamp', position: { x: 100, y: 100 }, config: { path: 'room/lamp' }, disabled: false },
      wait: { id: 'wait', type: 'delay', name: 'Device', position: { x: 300, y: 100 }, config: { delayMs: delay }, disabled: false },
      rep: { id: 'rep', type: 'point', name: 'Report', position: { x: 500, y: 100 }, config: { path: 'room/lamp' }, disabled: false },
    });
    const wires = [
      { id: 'w1', sourceNode: 'cmd', sourcePort: 'output', targetNode: 'wait', targetPort: 'input' },
      { id: 'w2', sourceNode: 'wait', sourcePort: 'output', targetNode: 'rep', targetPort: 'input' },
    ];
    const deploy = async (delay: number, connections = wires) => {
      expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes: device(delay), connections } })).ok()).toBeTruthy();
      expect((await request.post(`/api/flows/${FLOW}/deploy`)).ok()).toBeTruthy();
    };
    await deploy(1500);

    // The control is set up in the dialog of the command node.
    await page.goto(`/flow/${FLOW}`);
    await page.locator('.react-flow__node[data-id="cmd"]').dblclick();
    await expect(page.locator('#point-control')).toHaveValue('switch');
    await page.locator('#point-control-timeout').fill('3');
    await page.getByTestId('config-done').click();
    await expect(page.getByTestId('node-config')).toBeHidden();
    await page.locator('.react-flow__node[data-id="cmd"]').click({ button: 'right' });
    await page.getByRole('menuitem', { name: 'Show on dashboard' }).click();
    await expect(page.getByTestId('toast-link')).toBeVisible();

    await page.goto('/d/home');
    const other = await context.newPage();
    await other.goto('/d/home');
    const lamp = page.getByRole('switch', { name: 'lamp' });
    const otherLamp = other.getByRole('switch', { name: 'lamp' });
    await expect(lamp).toBeEnabled();
    await lamp.click();
    await expect(lamp).toHaveAttribute('aria-checked', 'mixed');
    await expect(otherLamp).toHaveAttribute('aria-checked', 'mixed');
    await expect(lamp).toHaveAttribute('aria-checked', 'true');
    await expect(otherLamp).toHaveAttribute('aria-checked', 'true');

    // The device does not answer: back to what it really is.
    await deploy(1500, wires.slice(0, 1));
    await expect(lamp).toBeEnabled();
    await lamp.click();
    await expect(lamp).toHaveAttribute('aria-checked', 'mixed');
    await expect(lamp).toHaveAttribute('aria-checked', 'true', { timeout: 8000 });
    await expect(tile(page, 'lamp')).toContainText('Not confirmed');

    // Without a running flow or without a connection there is nothing to operate.
    expect((await request.post(`/api/flows/${FLOW}/undeploy`)).ok()).toBeTruthy();
    await expect(lamp).toBeDisabled();
    await deploy(100);
    await expect(lamp).toBeEnabled();
    await context.setOffline(true);
    await expect(lamp).toBeDisabled();
    await context.setOffline(false);
    await expect(lamp).toBeEnabled();
    const point = await (await request.get('/api/points/room/lamp')).json();
    expect(point.value).toBe(true);
  });

  // The acceptance of phase D3: a dashboard with 20 tiles without typing a size, usable on a phone as it is.
  test('building a dashboard with 20 tiles in the page, publishing and using it at 360 px', async ({ page, context, request }) => {
    for (let n = 1; n <= 20; n++) {
      const control = n <= 3 ? { kind: 'switch' } : undefined;
      expect((await request.post('/api/points', { data: { path: `plant/sensor ${n}`, name: `Sensor ${n}`, kind: control ? 'boolean' : 'number', limits: {}, range: control ? undefined : { min: 0, max: 100 }, control } })).ok()).toBeTruthy();
    }
    const viewer = await context.newPage();
    await viewer.setViewportSize({ width: 360, height: 740 });
    await viewer.goto('/d/home');
    await page.goto('/d/home');
    await page.bringToFront(); // a page in the background draws once a second
    await page.getByTestId('dashboard-edit').click();
    await page.getByTestId('section-add').click();
    await page.getByTestId('tile-add').first().click();
    const picks = page.getByTestId('point-picker').getByTestId('pick');
    await expect(picks).toHaveCount(20);
    for (let n = 0; n < 20; n++) await picks.nth(n).click();
    await page.keyboard.press('Escape');
    await expect(page.getByTestId('tile')).toHaveCount(20);
    await page.getByLabel('Size of Sensor 20').selectOption('wide');
    await page.getByLabel('View of Sensor 20').selectOption('bar');
    await page.getByRole('button', { name: 'Show Sensor 20 first on a small screen' }).click();

    // Drag with the mouse, move with the keyboard, take it back.
    const names = () => page.getByTestId('tile').evaluateAll((tiles) => tiles.map((tile) => tile.querySelector('.db-name')?.textContent));
    const before = await names();
    const grip = page.getByRole('button', { name: `Move ${before[0]}`, exact: true });
    await grip.hover(); // scrolls to the top
    const target = (await page.getByTestId('tile').nth(3).boundingBox())!;
    await page.mouse.down();
    await page.mouse.move(target.x + target.width / 2, target.y + target.height / 2, { steps: 5 });
    await page.mouse.move(target.x + target.width - 8, target.y + target.height - 8, { steps: 5 });
    await page.mouse.up();
    await expect.poll(async () => (await names()).indexOf(before[0])).toBeGreaterThan(0);
    await page.keyboard.press('Control+z');
    expect(await names()).toEqual(before);
    await grip.focus();
    await page.keyboard.press('ArrowRight');
    await expect.poll(async () => (await names())[1]).toBe(before[0]);

    // Nobody sees the draft before it is published, and a reload keeps it.
    await expect(viewer.getByTestId('tile')).toHaveCount(0);
    await page.reload();
    await page.getByTestId('dashboard-edit').click();
    await expect(page.getByTestId('tile')).toHaveCount(20);
    await page.getByTestId('draft-publish').click();
    await expect(page.getByTestId('dashboard-editor')).toHaveCount(0);

    await viewer.bringToFront();
    await expect(viewer.getByTestId('tile')).toHaveCount(20);
    await expect(viewer.getByTestId('tile').first()).toContainText('Sensor 20');
    expect(await viewer.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
  });

  test('two people editing: nothing is overwritten without a question', async ({ page, request }) => {
    expect((await request.post('/api/points', { data: { path: 'a', name: 'Alpha', kind: 'number', limits: {} } })).ok()).toBeTruthy();
    expect((await request.post('/api/points', { data: { path: 'b', name: 'Beta', kind: 'number', limits: {} } })).ok()).toBeTruthy();
    await page.goto('/d/home');
    await page.getByTestId('dashboard-edit').click();
    await page.getByTestId('section-add').click();
    await page.getByTestId('tile-add').first().click();
    await page.getByTestId('point-picker').getByTestId('pick').filter({ hasText: 'Alpha' }).click();
    await page.keyboard.press('Escape');
    expect((await request.post('/api/dashboards/home/tiles', { data: { point: 'b', section: 'Theirs' } })).ok()).toBeTruthy();
    await expect(page.getByTestId('draft-conflict')).toBeVisible();
    await page.getByTestId('draft-publish').click();
    await page.getByRole('button', { name: 'Discard my draft' }).click();
    await expect(tile(page, 'Beta')).toBeVisible();
    await expect(page.getByTestId('tile')).toHaveCount(1);
  });

  test('a point keeps its history and a large tile draws it', async ({ page, request }) => {
    expect((await request.post('/api/points', { data: { path: 'boiler', name: 'Boiler', kind: 'number', limits: { warnHigh: 80 } } })).ok()).toBeTruthy();
    // Switched on in the editor, without a deploy.
    await page.goto('/');
    await page.getByTitle('Data points').click();
    await page.getByRole('button', { name: 'Edit Boiler' }).click();
    await page.getByLabel('Keep history').selectOption('30');
    await page.getByTestId('point-tray-done').click();
    await expect(page.getByTestId('point-tray')).toHaveCount(0);

    const flow = { nodes: { i: { id: 'i', type: 'inject', name: 'Boiler', position: { x: 100, y: 100 }, config: { injectOnce: true, payload: { payload: 61.5 } }, disabled: false }, p: { id: 'p', type: 'point', name: 'Boiler', position: { x: 400, y: 100 }, config: { path: 'boiler' }, disabled: false } }, connections: [{ id: 'c', sourceNode: 'i', sourcePort: 'output', targetNode: 'p', targetPort: 'input' }] };
    const { id } = (await (await request.post('/api/flows', { data: { name: 'History' } })).json()) as { id: string };
    try {
      expect((await request.put(`/api/flows/${id}`, { data: flow })).ok()).toBeTruthy();
      expect((await request.post(`/api/flows/${id}/deploy`)).ok()).toBeTruthy();
      expect((await request.post('/api/dashboards/home/tiles', { data: { point: 'boiler', section: 'Cellar', size: 'large' } })).ok()).toBeTruthy();
      await expect.poll(async () => ((await (await request.get('/api/point-history/boiler')).json()) as { times: number[] }).times.length).toBeGreaterThan(0);

      await page.goto('/d/home');
      const chart = tile(page, 'Boiler').getByTestId('chart');
      await expect(chart.locator('canvas')).toBeVisible();
      await expect(chart).toHaveAttribute('aria-label', /last 24 h: from 61.5 to 61.5/);
      await chart.focus();
      await page.keyboard.press('ArrowLeft');
      await expect(chart.locator('output')).toContainText('61.5');
      await tile(page, 'Boiler').getByRole('button', { name: '30 days' }).click();
      await expect(chart).toHaveAttribute('aria-label', /last 30 days/);
      await page.reload();
      await expect(chart).toHaveAttribute('aria-label', /last 30 days/);
    } finally {
      await request.delete(`/api/flows/${id}`);
    }
  });

  test('an unknown dashboard says so', async ({ page }) => {
    await page.goto('/d/nope');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('This dashboard does not exist');
  });
});
