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
    for (const section of board.sections) for (const t of section.tiles) await request.delete(`/api/dashboards/home/tiles/${t.id}`);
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
    await expect(temperature.getByTestId('tile-status')).toContainText('Warning: from 20');
    await expect(dashboard.getByRole('heading', { level: 1 })).toHaveText('1 notice');

    expect((await request.post(`/api/flows/${FLOW}/undeploy`)).ok()).toBeTruthy();
    await expect(temperature).toHaveAttribute('data-tone', 'stale');
    await expect(temperature.getByTestId('tile-status')).toContainText('Source stopped');

    await dashboard.bringToFront();
    await temperature.getByRole('button').click();
    await expect(dashboard.getByTestId('tile-details')).toContainText('living-room/temperature');
    await dashboard.getByTestId('tile-remove').click();
    await dashboard.getByTestId('tile-remove').click();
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
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('2 values are missing');
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
    await context.setOffline(true);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('No connection');
    await expect(tile(page, 'First')).toHaveAttribute('data-tone', 'offline');
    await context.setOffline(false);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('2 values are missing');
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

  test('an unknown dashboard says so', async ({ page }) => {
    await page.goto('/d/nope');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('This dashboard does not exist');
  });
});
