import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import i18n from 'i18next';
import '../i18n';
import { authEn } from '../i18n/auth';
import { dashboardEn } from '../i18n/dashboard';
import { DashboardApp } from '../dashboard/DashboardApp';
import { applyMessage } from '../dashboard/live';
import { sandboxDocument } from '../dashboard/sandbox';
import type { DashboardTile, Notice, PointState } from '../types/generated';

const point = (path: string, patch: Partial<PointState>): PointState => ({
  path,
  name: path,
  kind: 'auto',
  value: null,
  updatedAt: new Date().toISOString(),
  staleAfter: 0,
  level: 'normal',
  active: true,
  listening: true,
  defined: true,
  definition: { path, kind: 'auto', limits: {} },
  ...patch,
});
const notice = (id: string, patch: Partial<Notice> = {}): Notice => ({ id, level: 'info', text: `Text ${id}`, at: new Date().toISOString(), ...patch });

const posted = vi.fn();
const images = vi.fn();
const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
  if (init?.method === 'POST') return posted(url, JSON.parse(String(init.body)));
  if (url.includes('/image?')) return images(url);
  if (url === '/api/me') return { ok: true, status: 200, json: async () => ({ editor: true, edit: true, dashboards: [] }) };
  return { ok: true, status: 200, json: async () => [] };
});

async function show(points: PointState[], tiles: DashboardTile[] = points.map((p, i) => ({ id: `t${i}`, point: p.path, size: 'large' })), notices: Notice[] = []) {
  render(<DashboardApp id="home" />);
  await act(async () => undefined);
  act(() => applyMessage({ type: 'snapshot', serverTime: new Date().toISOString(), dashboard: { id: 'home', name: '', revision: 1, sections: [{ id: 's', name: '', tiles }] }, points, notices }));
}
const tell = (notices: Notice[]) => act(() => applyMessage({ type: 'notices', serverTime: new Date().toISOString(), points: [], notices }));
const heading = () => screen.getByRole('heading', { level: 1 }).textContent;

beforeEach(() => {
  i18n.addResourceBundle('en', 'translation', { auth: authEn, dashboard: dashboardEn }, true, true);
  window.sessionStorage.clear();
  window.localStorage.clear();
  vi.stubGlobal('WebSocket', class { close() {} });
  vi.stubGlobal('fetch', fetchMock);
  posted.mockReset().mockResolvedValue({ ok: true, status: 204 });
  images.mockReset();
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
    this.dispatchEvent(new Event('close'));
  };
});
afterEach(() => {
  vi.unstubAllGlobals();
});

describe('notices', () => {
  it('count by their level, and hiding one does not settle it', async () => {
    await show([point('a', { value: 1 })]);
    tell([notice('1')]);
    expect(heading()).toBe('All is well');
    expect(screen.getByTestId('notice').textContent).toContain('Text 1');
    tell([notice('1'), notice('2', { level: 'alarm', title: 'Pump' })]);
    expect(heading()).toBe('1 notice');
    // The newest is on top.
    fireEvent.click(within(screen.getAllByTestId('notice')[0]).getByRole('button', { name: 'Hide on this screen' }));
    expect(screen.getAllByTestId('notice')).toHaveLength(1);
    expect(heading()).toBe('1 notice');
    fireEvent.click(screen.getByRole('button', { name: 'Show 1 hidden notice' }));
    expect(screen.getAllByTestId('notice')).toHaveLength(2);
    tell([]);
    expect(screen.queryByTestId('notice')).toBeNull();
    expect(heading()).toBe('All is well');
  });
});

describe('an alarm', () => {
  const alarm = (patch: Partial<Notice> = {}) => notice('a', { level: 'alarm', title: 'Oven', acknowledge: true, ...patch });

  it('is acknowledged with its button and says by whom', async () => {
    await show([point('p', { value: 1 })], undefined, [alarm()]);
    fireEvent.click(screen.getByRole('button', { name: 'Acknowledge' }));
    await act(async () => undefined);
    expect(posted).toHaveBeenCalledWith('/api/dashboards/home/answers', { question: 'a', value: true });
    tell([alarm({ acknowledge: undefined, acknowledged: true, acknowledgedBy: 'ada' })]);
    expect(screen.queryByRole('button', { name: 'Acknowledge' })).toBeNull();
    expect(screen.getByTestId('notice').textContent).toContain('acknowledged by ada');
    expect(heading()).toBe('1 notice');
  });

  it('says when somebody else was faster', async () => {
    posted.mockResolvedValue({ ok: false, status: 404 });
    await show([point('p', { value: 1 })], undefined, [alarm()]);
    fireEvent.click(screen.getByRole('button', { name: 'Acknowledge' }));
    expect((await screen.findByRole('alert')).textContent).toBe('This was acknowledged already or is over.');
  });
});

describe('a question', () => {
  it('is answered with yes or no and says when it was too late', async () => {
    posted.mockResolvedValue({ ok: false, status: 404 });
    await show([point('a', { value: 1 })], undefined, [notice('q', { question: { kind: 'yesno' }, until: new Date(Date.now() + 170_000).toISOString() })]);
    expect(heading()).toBe('1 open question');
    expect(screen.getByTestId('question').textContent).toContain('3 min left');
    tell([notice('q', { question: { kind: 'yesno' } }), notice('w', { level: 'warning' })]);
    expect(heading()).toBe('1 notice, 1 open question');
    fireEvent.click(screen.getByRole('button', { name: 'No' }));
    expect(posted).toHaveBeenCalledWith('/api/dashboards/home/answers', { question: 'q', value: false });
    expect((await screen.findByRole('alert')).textContent).toBe('This question is not open any more.');
  });

  it('takes a form and leaves out what is empty', async () => {
    await show([], [], [
      notice('q', {
        question: {
          kind: 'form',
          fields: [
            { name: 'n', label: 'Count', kind: 'number', required: true },
            { name: 'note', kind: 'text' },
            { name: 'ok', kind: 'boolean' },
            { name: 'size', kind: 'select', options: ['S', 'M'] },
          ],
        },
      }),
    ]);
    fireEvent.change(screen.getByLabelText('Count'), { target: { value: '3' } });
    fireEvent.click(screen.getByLabelText('ok'));
    fireEvent.change(screen.getByLabelText(/^size/), { target: { value: 'M' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    expect(posted).toHaveBeenCalledWith('/api/dashboards/home/answers', { question: 'q', value: { n: 3, ok: true, size: 'M' } });
    await act(async () => undefined);
  });
});

describe('a form', () => {
  it('stays open with what was typed until the server takes it', async () => {
    const form = point('order', { definition: { path: 'order', kind: 'auto', limits: {}, control: { kind: 'form', label: 'Order', fields: [{ name: 'what', kind: 'text', required: true }] } } });
    posted.mockResolvedValue({ ok: false, status: 409 });
    await show([form]);
    fireEvent.click(within(screen.getByTestId('tile-control')).getByRole('button', { name: 'Order' }));
    const dialog = screen.getByTestId('form-dialog');
    fireEvent.change(within(dialog).getByLabelText('what'), { target: { value: 'Tea' } });
    // Neither a click beside it nor one Escape drops what was typed.
    fireEvent.click(dialog);
    expect(fireEvent(dialog, new Event('cancel', { cancelable: true }))).toBe(false);
    expect(within(dialog).getByRole('button', { name: 'Discard input?' })).toBeInTheDocument();
    expect(fireEvent(dialog, new Event('cancel', { cancelable: true }))).toBe(true);
    fireEvent.click(within(dialog).getByRole('button', { name: 'Order' }));
    await within(dialog).findByRole('alert');
    expect(within(dialog).getByLabelText<HTMLInputElement>('what').value).toBe('Tea');
    posted.mockResolvedValue({ ok: true, status: 202, json: async () => form });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Order' }));
    await waitFor(() => expect(screen.queryByTestId('form-dialog')).toBeNull());
    expect(posted.mock.lastCall![1]).toMatchObject({ point: 'order', value: { what: 'Tea' } });
  });
});

describe('a table', () => {
  const rows = [{ name: 'Ada', n: 1234.5, on: true }, { name: 'Bob', extra: { a: 1 } }];
  it('shows every property, or the chosen columns', async () => {
    const plain = point('a', { kind: 'table', value: rows });
    await show([plain, { ...plain, path: 'b', name: 'b', definition: { ...plain.definition, columns: [{ key: 'n', label: 'Number' }, { key: 'name' }] } }]);
    const [first, second] = screen.getAllByRole('table');
    const text = (table: HTMLElement) => within(table).getAllByRole('row').map((row) => [...row.children].map((cell) => cell.textContent).join('|'));
    expect(text(first)).toEqual(['name|n|on|extra', 'Ada|1,234.5|Yes|', 'Bob|||{"a":1}']);
    expect(text(second)).toEqual(['Number|name', '1,234.5|Ada', '|Bob']);
  });
  it('is a count where there is no room', async () => {
    await show([point('a', { kind: 'table', value: rows })], [{ id: 't', point: 'a', size: 'small' }]);
    expect(screen.queryByRole('table')).toBeNull();
    expect(screen.getByTestId('tile-value').textContent).toBe('2 rows');
  });
});

describe('an image', () => {
  it('is loaded again when it changes, one at a time', async () => {
    const release: (() => void)[] = [];
    images.mockImplementation(() => new Promise((resolve) => release.push(() => resolve({ ok: true, status: 200, blob: async () => new Blob(['x']) }))));
    let n = 0;
    // jsdom has neither.
    Object.assign(URL, { createObjectURL: () => `blob:${++n}`, revokeObjectURL: () => undefined });
    const picture = point('cam', { kind: 'image', value: 'v1' });
    await show([picture]);
    for (const value of ['v2', 'v3']) act(() => applyMessage({ type: 'points', serverTime: new Date().toISOString(), points: [{ ...picture, value }] }));
    expect(images).toHaveBeenCalledTimes(1);
    await act(async () => release[0]());
    expect((await screen.findByTestId('tile-image')).getAttribute('src')).toBe('blob:1');
    expect(images).toHaveBeenCalledTimes(2);
    await act(async () => release[1]());
    await waitFor(() => expect(screen.getByTestId('tile-image').getAttribute('src')).toBe('blob:2'));
    expect(images).toHaveBeenCalledTimes(2);
  });
});

describe('a custom tile', () => {
  it('runs in a sandbox without the origin of the page', async () => {
    const custom = { name: 'Mine', html: '<b data-point="a"></b>', points: ['a'] };
    await show([point('a', { value: 9, level: 'alarm', limit: 5, limitHigh: true })], [{ id: 't', point: '', size: 'wide', custom }]);
    const frame = screen.getByTestId('tile-frame');
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts');
    expect(frame.getAttribute('srcdoc')).toBe(sandboxDocument(custom.html));
    expect(sandboxDocument('')).toContain("default-src 'none'");
    // Its points count in the headline like those of any tile.
    expect(heading()).toBe('1 notice');
  });

  it('starts with an example for the chosen point', async () => {
    fetchMock.mockImplementation(async (url: string) => ({ ok: true, status: 200, json: async () => (url === '/api/points' ? [point('b', { name: 'A < B' })] : url === '/api/me' ? { editor: true, edit: true, dashboards: [] } : []) }));
    await show([], []);
    fireEvent.click(await screen.findByTestId('dashboard-start'));
    fireEvent.click(await screen.findByTestId('custom-add'));
    const html = () => within(screen.getByTestId('custom-dialog')).getByLabelText<HTMLTextAreaElement>('HTML, CSS and JavaScript');
    expect(html().value).toBe('');
    fireEvent.click(await screen.findByRole('checkbox', { name: 'A < B b' }));
    expect(html().value).toContain('<p>A &#60; B: <b data-point="b"></b></p>');
    fireEvent.change(html(), { target: { value: 'mine' } });
    fireEvent.click(screen.getByRole('checkbox', { name: 'A < B b' }));
    expect(html().value).toBe('mine');
  });

  it('is written in the editor and published with its points', async () => {
    fetchMock.mockImplementationOnce(async () => ({ ok: true, status: 200, json: async () => [] }));
    await show([], []);
    fireEvent.click(await screen.findByTestId('dashboard-edit'));
    fireEvent.click(await screen.findByTestId('tile-add'));
    fireEvent.click(screen.getByTestId('custom-add'));
    const dialog = screen.getByTestId('custom-dialog');
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Mine' } });
    fireEvent.change(within(dialog).getByLabelText('HTML, CSS and JavaScript'), { target: { value: '<p>Hi</p>' } });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Apply' }));
    expect(screen.queryByTestId('custom-dialog')).toBeNull();
    expect(screen.getByTestId('tile-frame').getAttribute('srcdoc')).toContain('<p>Hi</p>');
    fireEvent.click(screen.getByRole('button', { name: 'Edit the content of Mine' }));
    expect(within(screen.getByTestId('custom-dialog')).getByLabelText<HTMLTextAreaElement>('HTML, CSS and JavaScript').value).toBe('<p>Hi</p>');
  });
});
