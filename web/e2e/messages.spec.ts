import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { test, expect } from '@playwright/test';

/** Notices, questions and custom tiles against the real server (phase D6). */

const FLOW = 'tell-flow';
const node = (id: string, type: string, config: object) => ({ id, type, name: id, position: { x: 100, y: 100 }, config, disabled: false });
const wire = (id: string, sourceNode: string, sourcePort: string, targetNode: string) => ({ id, sourceNode, sourcePort, targetNode, targetPort: 'input' });

test.describe('messages and custom tiles', () => {
  test.beforeEach(async ({ request }) => {
    await request.delete(`/api/flows/${FLOW}`).catch(() => undefined);
    expect((await request.post('/api/flows', { data: { id: FLOW, name: 'Tell' } })).ok()).toBeTruthy();
  });
  test.afterEach(async ({ request }) => {
    await request.delete(`/api/flows/${FLOW}`);
    const board = await (await request.get('/api/dashboards/home')).json();
    await request.put('/api/dashboards/home', { data: { name: '', revision: board.revision, sections: [] } });
    for (const point of await (await request.get('/api/points')).json()) await request.delete(`/api/points/${point.path}`);
  });

  test('a flow asks, one page answers, and the question is gone on both', async ({ page, context, request }) => {
    const nodes = {
      go: node('go', 'inject', { injectOnce: true, payload: { payload: 'Close the garage?' } }),
      ask: node('ask', 'ask', { title: 'Garage' }),
      tell: node('tell', 'notify', { title: 'Answer', level: 'warning', seconds: 0 }),
    };
    const connections = [wire('1', 'go', 'output', 'ask'), wire('2', 'ask', 'answer', 'tell')];
    expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes, connections } })).ok()).toBeTruthy();
    const other = await context.newPage();
    await page.goto('/d/home');
    await other.goto('/d/home');
    expect((await request.post(`/api/flows/${FLOW}/deploy`)).ok()).toBeTruthy();
    for (const p of [page, other]) await expect(p.getByTestId('question')).toContainText('Close the garage?');
    await page.setViewportSize({ width: 360, height: 740 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
    await page.getByRole('button', { name: 'Yes' }).click();
    for (const p of [page, other]) {
      await expect(p.getByTestId('question')).toHaveCount(0);
      await expect(p.getByTestId('notice')).toContainText('true');
    }
    // What a flow told ends with it.
    expect((await request.post(`/api/flows/${FLOW}/undeploy`)).ok()).toBeTruthy();
    await expect(page.getByTestId('notice')).toHaveCount(0);
  });

  test('a failed message is kept, shown and sent again', async ({ page, request }) => {
    const nodes = (code: string) => ({
      go: node('go', 'inject', { injectOnce: true, payload: { payload: 21 } }),
      check: node('check', 'function', { code }),
      tell: node('tell', 'notify', { title: 'Done', level: 'info', seconds: 0 }),
    });
    const connections = [wire('1', 'go', 'output', 'check'), wire('2', 'check', '0', 'tell')];
    const deploy = async (code: string) => {
      expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes: nodes(code), connections } })).ok()).toBeTruthy();
      expect((await request.post(`/api/flows/${FLOW}/deploy?mode=nodes`)).ok()).toBeTruthy();
    };
    expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes: nodes('return msg;'), connections } })).ok()).toBeTruthy();
    await page.goto(`/flow/${FLOW}`);
    await page.getByTestId('sidebar-tab-failed').click();
    await page.getByRole('button', { name: 'Keep them' }).click();
    await expect(page.getByText('Takes effect when you deploy the flow.')).toBeVisible();
    await expect.poll(async () => (await (await request.get(`/api/flows/${FLOW}`)).json()).config.keepFailed).toBe('unhandled');

    await deploy("throw new Error('out of order');");
    const row = page.getByTestId('failed-message');
    await expect(row.getByTestId('failed-error')).toContainText('out of order');
    await expect(page.getByTestId('sidebar-badge-failed')).toHaveText('1');
    await row.getByRole('button', { name: 'Show the message' }).click();
    await expect(row.getByTestId('failed-content')).toContainText('payload');
    await row.getByRole('button', { name: 'Send again' }).click();
    await expect(row).toContainText('sent again 1 time');

    const fixed = nodes('return msg;');
    fixed.go.config = { payload: { payload: 21 } };
    expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes: fixed, connections } })).ok()).toBeTruthy();
    expect((await request.post(`/api/flows/${FLOW}/deploy`)).ok()).toBeTruthy();
    await page.getByRole('button', { name: 'Send all again' }).click();
    await expect(page.getByText('No failed messages')).toBeVisible();
    await expect(page.getByTestId('sidebar-badge-failed')).toHaveCount(0);
  });

  test('an alarm is acknowledged on one page and stays until it is over', async ({ page, context, request }) => {
    const nodes = {
      hot: node('hot', 'inject', { injectOnce: true, payload: { payload: 95 } }),
      alarm: node('alarm', 'alarm', { title: 'Oven', unit: '°C', alarmHigh: 90, warnHigh: 80, hysteresis: 2 }),
    };
    const connections = [wire('1', 'hot', 'output', 'alarm')];
    expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes, connections } })).ok()).toBeTruthy();
    const other = await context.newPage();
    await page.goto('/d/home');
    await other.goto('/d/home');
    expect((await request.post(`/api/flows/${FLOW}/deploy`)).ok()).toBeTruthy();
    for (const p of [page, other]) await expect(p.getByTestId('notice')).toContainText('alarm, 95 °C (limit 90 °C)');
    await page.getByRole('button', { name: 'Acknowledge' }).click();
    for (const p of [page, other]) {
      await expect(p.getByRole('button', { name: 'Acknowledge' })).toHaveCount(0);
      await expect(p.getByTestId('notice')).toContainText('acknowledged');
    }
    await page.evaluate((flowId) => {
      const socket = new WebSocket(`ws://${window.location.host}/ws`);
      socket.onopen = () => socket.send(JSON.stringify({ type: 'message:send', data: { flowId, nodeId: 'alarm', payload: { payload: 50 } } }));
    }, FLOW);
    for (const p of [page, other]) await expect(p.getByTestId('notice')).toHaveCount(0);
  });

  test('a custom tile shows its points and reaches nothing else', async ({ page, request }) => {
    // Another server that would notice a request.
    const seen: string[] = [];
    const spy: Server = createServer((req, res) => {
      seen.push(req.url ?? '');
      res.setHeader('Access-Control-Allow-Origin', '*');
      res.end('ok');
    });
    await new Promise<void>((resolve) => spy.listen(0, '127.0.0.1', resolve));
    const outside = `http://127.0.0.1:${(spy.address() as AddressInfo).port}`;
    try {
      const nodes = { go: node('go', 'inject', { injectOnce: true, payload: { payload: 21.5 } }), p: node('p', 'point', { path: 'room/temp' }) };
      expect((await request.put(`/api/flows/${FLOW}`, { data: { nodes, connections: [wire('1', 'go', 'output', 'p')] } })).ok()).toBeTruthy();
      expect((await request.post(`/api/flows/${FLOW}/deploy`)).ok()).toBeTruthy();
      expect((await request.post('/api/points', { data: { path: 'room/secret', kind: 'auto', limits: {} } })).ok()).toBeTruthy();
      const html = `<p>Now <b data-point="room/temp"></b></p><img src="${outside}/img"><ol></ol>
<script>
  const say = (text) => { const li = document.createElement('li'); li.textContent = text; document.querySelector('ol').append(li); };
  const attempt = async (name, run) => { try { await run(); say(name + ' worked'); } catch { say(name + ' failed'); } };
  gored.onChange((points) => say('points ' + Object.keys(points).join()));
  (async () => {
    await attempt('storage', () => localStorage.length);
    await attempt('parent', () => parent.document.title);
    await attempt('api', () => fetch('${'http://localhost:8081'}/api/flows'));
    await attempt('fetch', () => fetch('${outside}/fetch'));
    await attempt('socket', () => new Promise((resolve, reject) => { const s = new WebSocket('ws://localhost:8081/ws'); s.onopen = resolve; s.onerror = reject; }));
    say('done');
  })();
  const link = document.createElement('a'); link.href = '${outside}/link'; link.id = 'go'; link.textContent = 'go'; document.body.append(link);
</script>`;
      const board = await (await request.get('/api/dashboards/home')).json();
      const sections = [{ id: 's', name: '', tiles: [{ id: 'c', point: '', size: 'wide', custom: { name: 'Mine', html, points: ['room/temp'] } }] }];
      expect((await request.put('/api/dashboards/home', { data: { name: '', revision: board.revision, sections } })).ok()).toBeTruthy();

      await page.emulateMedia({ colorScheme: 'dark' });
      await page.goto('/d/home');
      const frame = page.frameLocator('[data-testid="tile-frame"]');
      await expect(frame.locator('b')).toHaveText('21.5');
      await expect(frame.getByText('done')).toBeVisible();
      const said = await frame.locator('li').allTextContents();
      expect(said).toEqual(expect.arrayContaining(['points room/temp', 'storage failed', 'parent failed', 'api failed', 'fetch failed', 'socket failed']));
      expect(said.join()).not.toContain('worked');
      // Same scheme as the page, or the browser puts a white ground below it.
      const scheme = () => getComputedStyle(document.documentElement).colorScheme;
      expect(await page.evaluate(scheme)).toBe('dark');
      expect(await frame.locator('html').evaluate(scheme)).toBe('dark');
      // Leaving with the values: by a link and by a script.
      await frame.locator('#go').click();
      await page.waitForTimeout(300);
      for (const p of page.frames().slice(1)) await p.evaluate((url) => void (location.href = url), `${outside}/leave`).catch(() => undefined);
      await page.waitForTimeout(500);
      expect(seen).toEqual([]);
      await expect(page).toHaveURL(/\/d\/home$/);
    } finally {
      spy.close();
    }
  });
});
