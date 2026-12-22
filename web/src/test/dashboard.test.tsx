import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import '../i18n';
import i18n from 'i18next';
import { authEn } from '../i18n/auth';
import { dashboardDe, dashboardEn } from '../i18n/dashboard';
import { conditionOf, formatAge, summarize } from '../dashboard/condition';
import { DashboardApp } from '../dashboard/DashboardApp';
import { applyMessage, connectDashboard, SILENCE_MS, useLiveStore } from '../dashboard/live';
import { formatNumber, formatValue, freePointPath } from '../lib/points';
import type { LiveMessage, PointState } from '../types/generated';

const NOW = Date.parse('2026-01-02T12:00:00.000Z');

function point(path: string, patch: Partial<PointState> = {}): PointState {
  return {
    path,
    name: path,
    kind: 'number',
    value: 21.5,
    updatedAt: new Date(NOW - 2000).toISOString(),
    staleAfter: 0,
    level: 'normal',
    active: true,
    defined: true,
    definition: { path, kind: 'auto', unit: '°C', limits: {} },
    ...patch,
  };
}

const snapshot = (points: PointState[], sections = [{ id: 's', name: 'House', tiles: points.map((p) => ({ id: `t-${p.path}`, point: p.path, size: 'small' as const })) }]): LiveMessage => ({
  type: 'snapshot',
  serverTime: new Date(NOW).toISOString(),
  dashboard: { id: 'home', name: '', revision: 1, sections },
  points,
});

class FakeSocket {
  static all: FakeSocket[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((event: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  close = vi.fn();
  constructor(readonly url: string) {
    FakeSocket.all.push(this);
  }
  say(message: LiveMessage) {
    this.onmessage?.({ data: JSON.stringify(message) });
  }
}

const fetchMock = vi.fn();
const lastSocket = () => FakeSocket.all[FakeSocket.all.length - 1];

beforeEach(() => {
  i18n.addResourceBundle('en', 'translation', { auth: authEn, dashboard: dashboardEn }, true, true);
  FakeSocket.all = [];
  vi.stubGlobal('WebSocket', FakeSocket);
  fetchMock.mockReset().mockResolvedValue({ ok: true, status: 200 });
  vi.stubGlobal('fetch', fetchMock);
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
    this.dispatchEvent(new Event('close'));
  };
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('what a value may claim', () => {
  it('knows current, stale, stopped and empty', () => {
    expect(conditionOf(point('a'), NOW)).toBe('current');
    expect(conditionOf(point('a', { staleAfter: 3 }), NOW)).toBe('current');
    expect(conditionOf(point('a', { staleAfter: 1 }), NOW)).toBe('stale');
    expect(conditionOf(point('a', { active: false }), NOW)).toBe('stopped');
    expect(conditionOf(point('a', { value: null }), NOW)).toBe('empty');
    expect(conditionOf(point('a', { value: false }), NOW)).toBe('current');
    expect(conditionOf(point('a', { value: 0 }), NOW)).toBe('current');
  });

  it('puts alarms first and never counts an old alarm as a current one', () => {
    const points = [point('w', { level: 'warning' }), point('a', { level: 'alarm' }), point('old', { level: 'alarm', active: false }), point('ok')];
    const summary = summarize(points, NOW);
    expect(summary.notices.map((p) => p.path)).toEqual(['a', 'w']);
    expect(summary.missing.map((p) => p.path)).toEqual(['old']);
  });

  it('writes ages and numbers in the language', () => {
    expect(formatAge(5000, 'en')).toBe('5 sec. ago');
    expect(formatAge(3 * 3600_000, 'de')).toBe('vor 3 Std.');
    expect(formatNumber(-1234.567, 'de')).toBe('\u22121.234,57');
    expect(formatNumber(4, 'de', 1)).toBe('4,0');
    expect(formatNumber(0.00123, 'en')).toBe('0.0012');
    const words = { on: 'On', off: 'Off', image: 'Image', rows: (count: number) => `${count} rows` };
    const door = point('d', { value: true, definition: { path: 'd', kind: 'boolean', trueText: 'Open', limits: {} } });
    expect(formatValue(door, 'en', words)).toBe('Open');
    expect(formatValue({ ...door, value: false }, 'en', words)).toBe('Off');
    expect(formatValue({ ...door, kind: 'table', value: [{}, {}] }, 'en', words)).toBe('2 rows');
    expect(formatValue({ ...door, kind: 'image', value: 'abc' }, 'en', words)).toBe('Image');
  });
});

describe('point paths', () => {
  it('are readable, valid and free', () => {
    expect(freePointPath('Büro Süd', 'Temp. (°C)', new Set())).toBe('büro-süd/temp-c');
    expect(freePointPath('House', 'Temp', new Set(['house/temp', 'house/temp-2']))).toBe('house/temp-3');
    expect(freePointPath('///', '…', new Set())).toBe('flow/value');
  });
});

describe('the connection', () => {
  it('is lost when the server falls silent, and comes back with a snapshot', async () => {
    vi.useFakeTimers({ now: NOW });
    const stop = connectDashboard('home');
    await vi.advanceTimersByTimeAsync(0);
    expect(lastSocket().url).toMatch(/\/api\/dashboards\/home\/live$/);
    lastSocket().say(snapshot([point('a')]));
    expect(useLiveStore.getState().status).toBe('live');

    await vi.advanceTimersByTimeAsync(SILENCE_MS - 5000);
    lastSocket().say({ type: 'alive', serverTime: new Date(Date.now()).toISOString(), points: [] });
    await vi.advanceTimersByTimeAsync(SILENCE_MS - 5000);
    expect(useLiveStore.getState().status).toBe('live');
    expect(useLiveStore.getState().points.a.value).toBe(21.5);
    await vi.advanceTimersByTimeAsync(8000);
    expect(useLiveStore.getState().status).toBe('offline');

    await vi.advanceTimersByTimeAsync(2000);
    expect(FakeSocket.all).toHaveLength(2);
    lastSocket().say(snapshot([point('b')]));
    expect(Object.keys(useLiveStore.getState().points)).toEqual(['b']);
    stop();
    expect(lastSocket().close).toHaveBeenCalled();
  });

  it('does not retry a dashboard that does not exist', async () => {
    vi.useFakeTimers({ now: NOW });
    fetchMock.mockResolvedValue({ ok: false, status: 404 });
    const stop = connectDashboard('nope');
    await vi.advanceTimersByTimeAsync(60_000);
    expect(useLiveStore.getState().status).toBe('missing');
    expect(fetchMock).toHaveBeenCalledTimes(1);
    stop();
  });

  it('works out ages by the server clock', () => {
    vi.useFakeTimers({ now: NOW + 3600_000 });
    applyMessage(snapshot([point('a')]));
    expect(useLiveStore.getState().clockOffset).toBe(-3600_000);
  });
});

describe('the dashboard page', () => {
  async function show(points: PointState[]) {
    render(<DashboardApp id="home" />);
    await waitFor(() => expect(FakeSocket.all.length).toBeGreaterThan(0));
    act(() => lastSocket().say(snapshot(points)));
  }

  it('is calm when all is well', async () => {
    await show([point('a'), point('b')]);
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('All is well');
    for (const tile of screen.getAllByTestId('tile')) expect(tile).toHaveAttribute('data-tone', 'normal');
    expect(screen.queryByTestId('tile-status')).toBeNull();
  });

  it('names what needs a look, in words too', async () => {
    await show([point('hot', { level: 'alarm', limit: 20, limitHigh: true }), point('gone', { active: false }), point('ok')]);
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('1 notice');
    const [hot, gone] = screen.getAllByTestId('tile');
    expect(hot).toHaveAttribute('data-tone', 'alarm');
    expect(within(hot).getByTestId('tile-status')).toHaveTextContent('Alarm: from 20 °C');
    expect(gone).toHaveAttribute('data-tone', 'stale');
    expect(within(gone).getByTestId('tile-status')).toHaveTextContent('Source stopped');
  });

  it('says so when the connection is gone and shows no value as current', async () => {
    await show([point('a', { level: 'alarm', limit: 20, limitHigh: true })]);
    act(() => lastSocket().onclose?.());
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('No connection');
    expect(screen.getByTestId('tile')).toHaveAttribute('data-tone', 'offline');
  });

  it('explains an empty dashboard', async () => {
    await show([]);
    expect(screen.getByText(/Show on dashboard/)).toBeInTheDocument();
  });

  it('removes a tile after asking', async () => {
    await show([point('a')]);
    fireEvent.click(within(screen.getByTestId('tile')).getByRole('button'));
    const button = await screen.findByTestId('tile-remove');
    fireEvent.click(button);
    expect(button).toHaveTextContent('Really remove?');
    fireEvent.click(button);
    await waitFor(() => expect(screen.queryByTestId('tile-details')).toBeNull());
    expect(fetchMock).toHaveBeenLastCalledWith('/api/dashboards/home/tiles/t-a', expect.objectContaining({ method: 'DELETE' }));
  });
});

it('has the same strings in both languages', () => {
  expect(Object.keys(dashboardDe).sort()).toEqual(Object.keys(dashboardEn).sort());
});
