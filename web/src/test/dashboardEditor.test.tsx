import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import i18n from 'i18next';
import '../i18n';
import { authEn } from '../i18n/auth';
import { dashboardDe, dashboardEn } from '../i18n/dashboard';
import * as api from '../dashboard/api';
import { DashboardApp } from '../dashboard/DashboardApp';
import * as d from '../dashboard/draft';
import { applyMessage } from '../dashboard/live';
import { scaleOf, viewOf, viewsFor } from '../dashboard/views';
import type { DashboardSection, DashboardSummary, PointDefinition, PointState } from '../types/generated';

const point = (path: string, value: PointState['value'] = 21.5, definition: Partial<PointDefinition> = {}): PointState => ({
  path,
  name: path.slice(path.lastIndexOf('/') + 1),
  kind: typeof value === 'number' ? 'number' : typeof value === 'boolean' ? 'boolean' : 'text',
  value,
  updatedAt: new Date().toISOString(),
  staleAfter: 0,
  level: 'normal',
  active: true,
  defined: true,
  definition: { path, kind: 'auto', limits: {}, ...definition },
});
const tile = (id: string, more = {}) => ({ id, point: `p/${id}`, size: 'small' as const, ...more });
const section = (id: string, ...ids: string[]): DashboardSection => ({ id, name: id.toUpperCase(), tiles: ids.map((t) => tile(t)) });
const order = (draft: { sections: DashboardSection[] }) => draft.sections.map((s) => `${s.id}:${s.tiles.map((t) => t.id).join('')}`).join(' ');

describe('the draft', () => {
  const draft: d.Draft = { name: '', sections: [section('x', 'a', 'b', 'c'), section('y'), section('z', 'd')] };

  it('moves tiles anywhere, and does nothing for the place they have', () => {
    expect(order(d.moveTile(draft, 'a', 'x', null))).toBe('x:bca y: z:d');
    expect(order(d.moveTile(draft, 'c', 'x', 'a'))).toBe('x:cab y: z:d');
    expect(order(d.moveTile(draft, 'b', 'z', 'd'))).toBe('x:ac y: z:bd');
    expect(order(d.moveTile(draft, 'b', 'y', null))).toBe('x:ac y:b z:d');
    expect(d.moveTile(draft, 'a', 'x', 'b')).toBe(draft);
    expect(d.moveTile(draft, 'a', 'x', 'a')).toBe(draft);
    expect(d.moveTile(draft, 'c', 'x', null)).toBe(draft);
    expect(d.moveTile(draft, 'nope', 'x', null)).toBe(draft);
  });

  it('steps through a section and over its edge', () => {
    let now = draft;
    const seen: string[] = [];
    for (let i = 0; i < 5; i++) seen.push(order((now = d.stepTile(now, 'a', 1))));
    expect(seen).toEqual(['x:bac y: z:d', 'x:bca y: z:d', 'x:bc y:a z:d', 'x:bc y: z:ad', 'x:bc y: z:da']);
    expect(d.stepTile(now, 'a', 1)).toBe(now);
    for (let i = 0; i < 5; i++) now = d.stepTile(now, 'a', -1);
    expect(order(now)).toBe(order(draft));
    expect(d.stepTile(draft, 'a', -1)).toBe(draft);
  });

  it('adds tiles, with a section if there is none', () => {
    const slider = point('p/s', 5, { control: { kind: 'slider', max: 10, step: 1 } });
    let now = d.addTile({ name: '', sections: [] }, null, point('p/n'));
    now = d.addTile(now, null, slider);
    expect(now.sections).toHaveLength(1);
    expect(now.sections[0].tiles.map((t) => [t.point, t.size])).toEqual([
      ['p/n', 'small'],
      ['p/s', 'wide'],
    ]);
    expect(now.sections[0].tiles[0].id).toMatch(/^[a-z0-9]{24}$/);
  });

  it('moves, renames and removes sections', () => {
    expect(order(d.moveSection(draft, 'z', -1))).toBe('x:abc z:d y:');
    expect(d.moveSection(draft, 'z', 1)).toBe(draft);
    expect(order(d.removeSection(draft, 'x'))).toBe('y: z:d');
    expect(d.renameSection(draft, 'x', 'X')).toBe(draft);
  });

  it('undoes and redoes, and a new change ends the redo', () => {
    let h = d.startHistory(draft);
    h = d.commit(h, d.rename(h.present, 'one'));
    h = d.commit(h, d.rename(h.present, 'two'));
    expect(d.commit(h, d.rename(h.present, 'two'))).toBe(h);
    h = d.undo(h);
    expect(h.present.name).toBe('one');
    expect(d.redo(h).present.name).toBe('two');
    h = d.commit(h, d.rename(h.present, 'three'));
    expect(d.redo(h)).toBe(h);
    expect(d.changesOf(h)).toBe(2);
    h = d.undo(d.undo(h));
    expect(h.present).toBe(draft);
    expect(d.undo(h)).toBe(h);
    for (let i = 0; i < 250; i++) h = d.commit(h, d.rename(h.present, `n${i}`));
    expect(h.past).toHaveLength(200);
    expect(d.changesOf(h)).toBe(250);
  });

  it('puts what is marked first on a small screen', () => {
    const marked = d.patchTile(draft, 'd', { first: true }).sections;
    expect(order({ sections: d.firstOnSmall(marked, 'First') })).toBe('first:d x:abc y: z:');
    expect(d.firstOnSmall(draft.sections, 'First')).toBe(draft.sections);
  });

  it('ignores a stored draft that is damaged', () => {
    localStorage.setItem('go-red.dashboard-draft.home', '{"name":1}');
    expect(d.loadDraft('home')).toBeNull();
    localStorage.setItem('go-red.dashboard-draft.home', '{');
    expect(d.loadDraft('home')).toBeNull();
    localStorage.clear();
  });
});

describe('views', () => {
  it('fit the point', () => {
    expect(viewsFor(point('a'))).toEqual(['']);
    expect(viewsFor(point('a', 5, { range: { min: 0, max: 10 } }))).toEqual(['', 'bar']);
    const slider = point('a', 5, { control: { kind: 'slider', max: 10, step: 1 } });
    expect(viewsFor(slider)).toEqual(['', 'value', 'bar']);
    const button = { kind: 'button' as const, noFeedback: true };
    expect(viewsFor(point('a', null, { control: button }))).toEqual(['']);
    expect(viewsFor(point('a', null, { control: { ...button, noFeedback: false } }))).toEqual(['', 'value']);
    expect(scaleOf(slider)).toEqual({ min: 0, max: 10 });
    expect(viewOf(tile('a', { view: 'bar' }), point('a'))).toBe('');
  });
});

/* The page */

/** jsdom has no PointerEvent, and without it no coordinates. */
const pointer = (target: Element | Window, type: string, clientX = 0, clientY = 0) => fireEvent(target, Object.assign(new MouseEvent(type, { bubbles: true, cancelable: true, clientX, clientY }), { pointerId: 1 }));

class FakeSocket {
  onmessage: unknown = null;
  onclose: unknown = null;
  close = vi.fn();
}
const answers = new Map<string, (body: any) => { status: number; body?: unknown }>();
const requests: { method: string; url: string; body: any }[] = [];
let list: DashboardSummary[] = [];

const POINTS = [point('house/temp', 21.5), point('house/lamp', true, { control: { kind: 'switch' } }), point('garden/level', 40, { unit: '%', range: { min: 0, max: 80 }, limits: { warnHigh: 60 } })];
const SECTIONS: DashboardSection[] = [
  { id: 's1', name: 'House', tiles: [{ id: 't1', point: 'house/temp', size: 'small' }, { id: 't2', point: 'house/lamp', size: 'small' }] },
  { id: 's2', name: 'Garden', tiles: [] },
];
const publish = (sections = SECTIONS, revision = 1, name = '') =>
  act(() => applyMessage({ type: 'snapshot', serverTime: new Date().toISOString(), dashboard: { id: 'home', name, revision, sections }, points: POINTS.slice(0, 2) }));
const puts = () => requests.filter((r) => r.method === 'PUT');

async function open(sections = SECTIONS, id = 'home') {
  const view = render(<DashboardApp id={id} />);
  publish(sections);
  fireEvent.click(await screen.findByTestId('dashboard-edit'));
  await screen.findByTestId('dashboard-editor');
  return view;
}
const sectionsNow = () => screen.getAllByTestId('section').map((s) => `${s.getAttribute('aria-label')}: ${within(s).queryAllByTestId('tile').map((t) => t.querySelector('.db-name')!.textContent).join(', ')}`);

beforeEach(() => {
  i18n.addResourceBundle('en', 'translation', { auth: authEn, dashboard: dashboardEn }, true, true);
  localStorage.clear();
  answers.clear();
  requests.length = 0;
  list = [];
  vi.stubGlobal('WebSocket', FakeSocket);
  vi.stubGlobal('fetch', async (url: string, init: RequestInit = {}) => {
    const method = init.method ?? 'GET';
    const body = init.body ? JSON.parse(String(init.body)) : undefined;
    requests.push({ method, url, body });
    const answer = answers.get(`${method} ${url}`)?.(body) ?? (url === '/api/points' ? { status: 200, body: POINTS } : url === '/api/dashboards' ? { status: 200, body: list } : { status: 200, body: {} });
    return { ok: answer.status < 300, status: answer.status, statusText: '', json: async () => answer.body };
  });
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

describe('editing', () => {
  it('has the same strings in both languages', () => {
    const keys = (o: object, prefix = ''): string[] => Object.entries(o).flatMap(([k, v]) => (typeof v === 'object' ? keys(v, `${prefix}${k}.`) : [`${prefix}${k}`]));
    expect(keys(dashboardDe)).toEqual(keys(dashboardEn));
  });

  it('publishes tiles that were changed, moved and added', async () => {
    answers.set('PUT /api/dashboards/home', (body) => ({ status: 200, body: { id: 'home', name: body.name, revision: 2, sections: body.sections } }));
    await open();
    expect(screen.getByTestId('draft-publish')).toBeDisabled();
    expect(screen.getAllByTestId('tile')[0].querySelector('.db-tile-in')).toHaveAttribute('inert');

    const name = screen.getByLabelText('Name of the dashboard');
    fireEvent.change(name, { target: { value: 'My house' } });
    fireEvent.blur(name);
    fireEvent.change(screen.getByLabelText('Size of temp'), { target: { value: 'large' } });
    fireEvent.change(screen.getByLabelText('View of lamp'), { target: { value: 'value' } });
    fireEvent.click(screen.getByLabelText('Show lamp first on a small screen'));

    // Over the edge of the section, with the focus.
    const handle = screen.getByLabelText('Move lamp');
    handle.focus();
    fireEvent.keyDown(handle, { key: 'ArrowRight' });
    expect(sectionsNow()).toEqual(['House: temp', 'Garden: lamp']);
    expect(screen.getByLabelText('Move lamp')).toHaveFocus();
    expect(screen.getByTestId('draft-said')).toHaveTextContent('lamp: place 1 of 1, Garden');

    // The picker stays open.
    fireEvent.click(screen.getAllByTestId('tile-add')[1]);
    const picker = screen.getByTestId('point-picker');
    await waitFor(() => expect(within(picker).getAllByTestId('pick')).toHaveLength(3));
    expect(within(picker).getAllByTestId('pick')[0]).toHaveAttribute('data-shown');
    fireEvent.change(within(picker).getByLabelText('Search data points'), { target: { value: 'gard lev' } });
    expect(within(picker).getByTestId('pick')).toHaveTextContent('40');
    fireEvent.click(within(picker).getByTestId('pick'));
    fireEvent.click(within(picker).getByTestId('pick'));
    fireEvent.click(within(picker).getByText('Close'));
    expect(sectionsNow()).toEqual(['House: temp', 'Garden: lamp, level, level']);
    expect(screen.getByTestId('draft-changes')).toHaveTextContent('Draft, 7 changes');

    fireEvent.click(screen.getByTestId('draft-publish'));
    await waitFor(() => expect(screen.queryByTestId('dashboard-editor')).not.toBeInTheDocument());
    const { body } = puts()[0];
    expect(body).toMatchObject({ name: 'My house', revision: 1, sections: [{ id: 's1', tiles: [{ id: 't1', size: 'large' }] }, { id: 's2', tiles: [{ id: 't2', view: 'value', first: true }, { point: 'garden/level' }, { point: 'garden/level' }] }] });
    expect(screen.getAllByTestId('tile')).toHaveLength(4);
    expect(d.loadDraft('home')).toBeNull();
  });

  it('undoes with the keyboard, but not while typing', async () => {
    await open();
    fireEvent.click(screen.getByLabelText('Delete House'));
    expect(sectionsNow()).toEqual(['Garden: ']);
    fireEvent.keyDown(screen.getByLabelText('Name of the dashboard'), { key: 'z', ctrlKey: true });
    expect(sectionsNow()).toEqual(['Garden: ']);
    fireEvent.keyDown(document.body, { key: 'z', ctrlKey: true });
    expect(sectionsNow()).toEqual(['House: temp, lamp', 'Garden: ']);
    fireEvent.keyDown(document.body, { key: 'Z', ctrlKey: true, shiftKey: true });
    expect(sectionsNow()).toEqual(['Garden: ']);
    fireEvent.click(screen.getByLabelText('Undo'));
    fireEvent.click(screen.getByLabelText('Move Garden up'));
    expect(sectionsNow()).toEqual(['Garden: ', 'House: temp, lamp']);
    expect(screen.getByLabelText('Move Garden down')).toHaveFocus();
    fireEvent.click(screen.getByTestId('section-add'));
    expect(screen.getAllByTestId('section')).toHaveLength(3);
  });

  it('drags a tile into another section, and Escape cancels', async () => {
    await open();
    const target = screen.getAllByTestId('section')[1];
    document.elementFromPoint = () => target;
    const drag = () => {
      pointer(screen.getByLabelText('Move temp'), 'pointerdown', 0, 200);
      pointer(window, 'pointermove', 50, 300);
    };
    drag();
    expect(target).toHaveAttribute('data-drop');
    fireEvent.keyDown(window, { key: 'Escape' });
    pointer(window, 'pointerup');
    expect(sectionsNow()).toEqual(['House: temp, lamp', 'Garden: ']);
    drag();
    pointer(window, 'pointerup');
    expect(sectionsNow()).toEqual(['House: lamp', 'Garden: temp']);
    // Before or after a tile, by the side of it the pointer is on.
    const lamp = document.querySelector<HTMLElement>('[data-tile="t2"]')!;
    lamp.getBoundingClientRect = () => ({ left: 0, top: 0, width: 100, height: 100 }) as DOMRect;
    lamp.parentElement!.getBoundingClientRect = () => ({ width: 300 }) as DOMRect;
    document.elementFromPoint = () => lamp;
    drag();
    expect(lamp).toHaveAttribute('data-drop', 'left');
    pointer(window, 'pointermove', 80, 300);
    expect(lamp).toHaveAttribute('data-drop', 'right');
    pointer(window, 'pointerup');
    expect(sectionsNow()).toEqual(['House: lamp, temp', 'Garden: ']);
  });

  it('keeps a draft when it is closed and across a reload, until it is discarded', async () => {
    const view = await open();
    expect(screen.getByTestId('draft-changes')).toBeEmptyDOMElement();
    expect(screen.queryByTestId('draft-discard')).not.toBeInTheDocument();
    fireEvent.click(screen.getByLabelText('Remove temp'));
    fireEvent.click(screen.getByTestId('draft-close'));
    expect(screen.queryByTestId('dashboard-editor')).not.toBeInTheDocument();
    expect(screen.getByText('Continue editing')).toBeInTheDocument();
    view.unmount();
    render(<DashboardApp id="home" />);
    publish();
    expect(screen.getAllByTestId('tile')).toHaveLength(2);
    fireEvent.click(await screen.findByText('Continue editing'));
    await screen.findByTestId('dashboard-editor');
    expect(sectionsNow()).toEqual(['House: lamp', 'Garden: ']);
    expect(screen.getByTestId('draft-changes')).toHaveTextContent('Draft, 1 change');
    fireEvent.click(screen.getByTestId('draft-discard'));
    fireEvent.click(screen.getByTestId('draft-discard'));
    expect(screen.getAllByTestId('tile')).toHaveLength(2);
    expect(screen.getByText('Edit')).toBeInTheDocument();
  });

  it('keeps a draft without storage as long as the page lives', async () => {
    const broken = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('full');
    });
    await open();
    fireEvent.click(screen.getByLabelText('Remove temp'));
    fireEvent.click(screen.getByTestId('draft-close'));
    broken.mockRestore();
    fireEvent.click(screen.getByText('Continue editing'));
    await screen.findByTestId('dashboard-editor');
    expect(sectionsNow()).toEqual(['House: lamp', 'Garden: ']);
    expect(d.loadDraft('home')?.changes).toBe(1);
  });

  it('starts an empty dashboard', async () => {
    await open([]);
    fireEvent.click(screen.getByTestId('tile-add'));
    fireEvent.click((await screen.findAllByTestId('pick'))[0]);
    expect(sectionsNow()).toEqual(['Section without a name: temp']);
  });
});

describe('two people editing', () => {
  it('says so and asks before it replaces the other version', async () => {
    answers.set('PUT /api/dashboards/home', (body) => (body.revision === 5 ? { status: 200, body: { id: 'home', ...body, revision: 6 } } : { status: 409 }));
    await open();
    publish(SECTIONS, 2, 'Theirs');
    expect(screen.getByLabelText('Name of the dashboard')).toHaveValue('Theirs'); // nothing to lose yet
    fireEvent.click(screen.getByLabelText('Remove temp'));
    publish(SECTIONS, 3);
    expect(screen.getByTestId('draft-conflict')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('draft-publish'));
    expect(puts()).toHaveLength(0);

    // Yet another version, of which this page has not heard.
    answers.set('GET /api/dashboards/home', () => ({ status: 200, body: { id: 'home', name: '', revision: 5, sections: SECTIONS } }));
    fireEvent.click(screen.getByText('Replace theirs with mine'));
    await waitFor(() => expect(puts()).toHaveLength(1));
    fireEvent.click(await screen.findByText('Replace theirs with mine'));
    await waitFor(() => expect(screen.queryByTestId('dashboard-editor')).not.toBeInTheDocument());
    expect(puts().map((r) => r.body.revision)).toEqual([3, 5]);
  });

  it('can take the other version', async () => {
    await open();
    fireEvent.click(screen.getByLabelText('Remove temp'));
    publish(SECTIONS, 2);
    fireEvent.click(screen.getByTestId('draft-publish'));
    fireEvent.click(screen.getByText('Discard my draft'));
    expect(screen.queryByTestId('dashboard-editor')).not.toBeInTheDocument();
    expect(d.loadDraft('home')).toBeNull();
    expect(puts()).toHaveLength(0);
  });

  it('keeps the draft when publishing is refused', async () => {
    answers.set('PUT /api/dashboards/home', () => ({ status: 403 }));
    await open();
    fireEvent.click(screen.getByLabelText('Remove temp'));
    fireEvent.click(screen.getByTestId('draft-publish'));
    expect(await screen.findByRole('alert')).toHaveTextContent('not allowed');
    expect(d.loadDraft('home')?.changes).toBe(1);
  });
});

describe('the page', () => {
  it('shows a bar with its limits', () => {
    render(<DashboardApp id="home" />);
    act(() => applyMessage({ type: 'snapshot', serverTime: new Date().toISOString(), dashboard: { id: 'home', name: '', revision: 1, sections: [{ id: 's', name: '', tiles: [{ id: 't', point: 'garden/level', size: 'small', view: 'bar' }] }] }, points: POINTS }));
    const meter = screen.getByRole('meter');
    expect(meter).toHaveAttribute('aria-valuenow', '40');
    expect(meter.getAttribute('aria-valuetext')).toMatch(/^40\s%$/);
    expect(meter.querySelector('b')).toHaveStyle({ width: '50%' });
    expect(meter.querySelector('i')).toHaveStyle({ left: '75%' });
  });

  it('puts marked tiles first when it is narrow', () => {
    const width = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(900);
    const marked = [{ ...SECTIONS[0], tiles: [SECTIONS[0].tiles[0], { ...SECTIONS[0].tiles[1], first: true }] }, SECTIONS[1]];
    const headings = () => screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent);
    const wide = render(<DashboardApp id="home" />);
    publish(marked);
    expect(headings()).toEqual(['House']);
    wide.unmount();
    width.mockReturnValue(360);
    render(<DashboardApp id="home" />);
    publish(marked);
    expect(headings()).toEqual(['First', 'House']);
    expect(screen.getAllByTestId('tile').map((t) => t.id)).toEqual(['tile-t2', 'tile-t1']);
  });

  it('links the dashboards and manages them', async () => {
    const go = vi.spyOn(api, 'openDashboard').mockImplementation(() => undefined);
    list = [
      { id: 'garden', name: 'Garden', tiles: 0 },
      { id: 'home', name: '', tiles: 2 },
    ];
    answers.set('GET /api/me', () => ({ status: 200, body: { editor: true, edit: true, dashboards: list.map((d) => ({ id: d.id, name: d.name, operate: true })) } }));
    answers.set('POST /api/dashboards', (body) => ({ status: 201, body: { id: 'new', ...body } }));
    answers.set('POST /api/dashboards/import', () => ({ status: 201, body: { dashboard: { id: 'in', name: '', revision: 1, sections: [] }, created: [], kept: ['house/temp'] } }));
    await open(SECTIONS, 'garden');
    const links = within(screen.getByRole('navigation')).getAllByRole('link');
    expect(links.map((a) => a.getAttribute('href'))).toEqual(['/d/home', '/d/garden', '/']);
    expect(links[1]).toHaveAttribute('aria-current', 'page');

    fireEvent.click(screen.getByText('More…'));
    fireEvent.change(screen.getByLabelText('New dashboard'), { target: { value: ' Cellar ' } });
    fireEvent.click(screen.getByText('Create'));
    await waitFor(() => expect(go).toHaveBeenCalledWith('new'));
    expect(requests.find((r) => r.method === 'POST')?.body.name).toBe('Cellar');

    await waitFor(() => expect(screen.getByTestId('dashboard-delete')).toBeEnabled());
    fireEvent.click(screen.getByTestId('dashboard-delete'));
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false);
    expect(screen.getByTestId('dashboard-delete')).toHaveTextContent('Delete “Dashboard”?');
    fireEvent.click(screen.getByTestId('dashboard-delete'));
    await waitFor(() => expect(go).toHaveBeenCalledWith('home'));

    const file = new File(['{}'], 'd.json');
    file.text = async () => '{"type":"go-red-dashboard"}';
    await waitFor(() => expect(screen.getByLabelText('Import…')).toBeEnabled());
    fireEvent.change(screen.getByLabelText('Import…'), { target: { files: [file] } });
    expect(await screen.findByTestId('import-kept')).toHaveTextContent('house/temp');
    expect(screen.getByText('Open the dashboard')).toHaveAttribute('href', '/d/in');
  });

  it('offers no editing to somebody who may only look', async () => {
    answers.set('GET /api/me', () => ({ status: 200, body: { user: 'guest', editor: true, edit: false, dashboards: [] } }));
    render(<DashboardApp id="home" />);
    publish();
    expect(await screen.findByText('Open editor')).toBeInTheDocument();
    expect(screen.queryByTestId('dashboard-edit')).not.toBeInTheDocument();
  });
});
