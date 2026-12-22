import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import '../i18n';
import i18n from 'i18next';
import { dashboardEn } from '../i18n/dashboard';
import { extentOf, hasHistory, rangesFor } from '../dashboard/historyData';
import { useLiveStore } from '../dashboard/live';
import { Tile } from '../dashboard/Tile';
import type { PointHistory, PointState, TileSize } from '../types/generated';

const chart = vi.hoisted(() => vi.fn());
// jsdom has no canvas; the real chart is tested in e2e/dashboard.spec.ts.
vi.mock('../dashboard/Chart', () => ({
  default: (props: { hours: number }) => {
    chart(props);
    return <div data-testid="chart">{props.hours}</div>;
  },
}));

const HOUR = 3_600_000;
const point = (patch: Partial<PointState> = {}, history = 30): PointState => ({
  path: 'hall/temp',
  name: 'Temp',
  kind: 'number',
  value: 21,
  staleAfter: 0,
  level: 'normal',
  active: true,
  defined: true,
  definition: { path: 'hall/temp', kind: 'auto', limits: {}, history },
  ...patch,
});
const empty: PointHistory = { from: 0, to: 24 * HOUR, times: [], mean: [], min: [], max: [], spans: [], onMs: 0 };
const numbers: PointHistory = { ...empty, times: [0, HOUR, 2 * HOUR, 3 * HOUR, 4 * HOUR], mean: [1, 2, null, 3, 4], min: [0, 2, null, 3, 4], max: [1, 9, null, 3, 4] };

const fetchMock = vi.fn();
const answer = (history: PointHistory) => fetchMock.mockResolvedValue({ ok: true, status: 200, json: () => Promise.resolve(history) });
const show = (p: PointState, size: TileSize, tools?: JSX.Element) => render(<Tile tile={{ id: 't', point: p.path, size }} point={p} now={0} online tools={tools} />);

beforeEach(() => {
  i18n.addResourceBundle('en', 'translation', { dashboard: dashboardEn }, true, true);
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
  chart.mockReset();
  window.localStorage.clear();
  useLiveStore.setState({ status: 'live', dashboard: { id: 'home', name: '', revision: 1, sections: [] } });
});
afterEach(() => {
  vi.unstubAllGlobals();
});

describe('history of a point', () => {
  it('knows what can be drawn and how far back', () => {
    expect(rangesFor(point({}, 1))).toEqual([24]);
    expect(rangesFor(point({}, 30))).toEqual([24, 168, 720]);
    expect(hasHistory(point({}, 0))).toBe(false);
    expect(hasHistory(point({ kind: 'text', value: 'x' }))).toBe(false);
    expect(extentOf(numbers)).toEqual({ low: 0, high: 9 });
    expect(extentOf(empty)).toBeNull();
  });

  it('a small tile shows only the value and asks for nothing', () => {
    show(point(), 'small');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('a wide tile draws a line that stops at a gap', async () => {
    answer(numbers);
    show(point(), 'wide');
    const spark = await screen.findByTestId('spark');
    expect(spark.querySelector('.db-spark-line')!.getAttribute('d')!.match(/M/g)).toHaveLength(2);
    expect(fetchMock.mock.calls[0][0]).toBe('/api/dashboards/home/history?point=hall%2Ftemp&hours=24&buckets=60');
  });

  it('a large tile shows the chart and remembers the range in this browser', async () => {
    answer(numbers);
    const { unmount } = show(point(), 'large');
    expect(await screen.findByTestId('chart')).toHaveTextContent('24');
    fireEvent.click(screen.getByRole('button', { name: '7 days' }));
    await waitFor(() => expect(screen.getByTestId('chart')).toHaveTextContent('168'));
    unmount();
    show(point(), 'large');
    expect(screen.getByRole('button', { name: '7 days' })).toHaveAttribute('aria-pressed', 'true');
    await screen.findByTestId('chart');
  });

  it('while editing it reads points the published dashboard does not have', async () => {
    answer(numbers);
    show(point(), 'wide', <span />);
    await screen.findByTestId('spark');
    expect(fetchMock.mock.calls[0][0]).toBe('/api/point-history/hall/temp?hours=24&buckets=60');
  });

  it('a boolean gets a band with the time it was on', async () => {
    answer({ ...empty, spans: [{ from: 0, to: 6 * HOUR, on: true }, { from: 12 * HOUR, to: 24 * HOUR, on: false }], onMs: 6 * HOUR });
    show(point({ kind: 'boolean', value: false }), 'wide');
    const band = await screen.findByRole('img', { name: 'On for 6.0 h in 24 h' });
    expect(band.querySelectorAll('i')).toHaveLength(2);
    expect(band.querySelector('i')).toHaveStyle({ left: '0%', width: '25%' });
  });

  it('says when there is nothing, or no answer', async () => {
    answer(empty);
    const { unmount } = show(point(), 'large');
    expect(await screen.findByText('Nothing recorded in this time')).toBeInTheDocument();
    unmount();
    fetchMock.mockResolvedValue({ ok: false, status: 500, statusText: 'x' });
    show(point({ path: 'hall/b' }), 'large');
    expect(await screen.findByText('The history could not be loaded.')).toBeInTheDocument();
  });
});
