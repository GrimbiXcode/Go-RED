import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchPoints: vi.fn(), fetchPoint: vi.fn(), fetchPointUsage: vi.fn(), savePoint: vi.fn(), deletePoint: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { POINTS_POLL_MS, PointsPanel } from '../components/PointsPanel';
import de from '../i18n/de';
import en from '../i18n/en';
import type { PointState } from '../types/generated';

const point = (path: string, patch: Partial<PointState> = {}): PointState => ({
  path,
  name: path.split('/').pop()!,
  kind: 'number',
  value: 21.5,
  staleAfter: 0,
  level: 'normal',
  active: true,
  defined: true,
  definition: { path, kind: 'number', unit: '°C', limits: {} },
  ...patch,
});
const temp = point('room/temp');
const old = point('cellar/old', { active: false, defined: false, value: null });

beforeEach(() => {
  api.fetchPoints.mockReset().mockResolvedValue([old, temp]);
  api.fetchPoint.mockReset().mockResolvedValue(temp);
  api.savePoint.mockReset().mockResolvedValue({});
  api.deletePoint.mockReset().mockResolvedValue(undefined);
  api.fetchPointUsage.mockReset().mockResolvedValue([
    {
      path: 'room/temp',
      nodes: [
        { flowId: 'f', flowName: 'Main', nodeId: 'n', nodeName: 'Report', nodeType: 'point' },
        { flowId: 's', flowName: 'Lib', nodeId: 'm', nodeName: '', nodeType: 'command', subflow: true },
      ],
      dashboards: [{ id: 'home', name: '', tiles: 1 }],
    },
    { path: 'cellar/old', nodes: [], dashboards: [] },
  ]);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const item = async (path: string) => (await screen.findByText(path)).closest<HTMLElement>('[data-testid="points-item"]')!;

describe('PointsPanel', () => {
  it('shows values, states and usage, and leads to the users', async () => {
    const onOpen = vi.fn();
    render(<PointsPanel onOpen={onOpen} />);
    const row = await item('room/temp');
    expect(within(row).getByTestId('points-value')).toHaveTextContent('21.5 °C');
    fireEvent.click(await within(row).findByRole('button', { name: 'Open the node Report in Main' }));
    expect(onOpen).toHaveBeenCalledWith({ kind: 'flow', id: 'f', name: 'Main' }, 'n');
    fireEvent.click(within(row).getByRole('button', { name: 'Open the node command in Subflow Lib' }));
    expect(onOpen).toHaveBeenLastCalledWith({ kind: 'subflow', id: 's', name: 'Lib' }, 'm');
    expect(within(row).getByRole('link')).toHaveAttribute('href', '/d/home');
    expect(within(row).getByRole('link')).toHaveTextContent('Start dashboard');
    const other = await item('cellar/old');
    expect(other).toHaveTextContent('No running flow, Without settings');
    expect(other).toHaveTextContent('Unused');
    fireEvent.change(screen.getByLabelText('Filter data points'), { target: { value: 'temp' } });
    expect(screen.queryByText('cellar/old')).toBeNull();
    fireEvent.change(screen.getByLabelText('Filter data points'), { target: { value: 'zzz' } });
    expect(screen.getByText('Nothing found')).toBeInTheDocument();
  });

  it('edits the settings, with the range, and shows what the server refuses', async () => {
    api.savePoint.mockRejectedValueOnce(new Error('the range is wrong'));
    render(<PointsPanel onOpen={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit temp' }));
    fireEvent.change(await screen.findByLabelText('Bar from'), { target: { value: '10' } });
    fireEvent.change(screen.getByLabelText('Bar to'), { target: { value: '30' } });
    fireEvent.click(screen.getByTestId('point-tray-done'));
    expect(await screen.findByRole('alert')).toHaveTextContent('the range is wrong');
    fireEvent.click(screen.getByTestId('point-tray-done'));
    await waitFor(() => expect(screen.queryByTestId('point-tray')).toBeNull());
    expect(api.savePoint).toHaveBeenLastCalledWith(expect.objectContaining({ path: 'room/temp', range: { min: 10, max: 30 } }));
  });

  it('asks before it deletes and names who still uses the point', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValue(true);
    render(<PointsPanel onOpen={vi.fn()} />);
    await within(await item('room/temp')).findByRole('link');
    const button = screen.getByRole('button', { name: 'Delete temp' });
    fireEvent.click(button);
    expect(confirm.mock.calls[0][0]).toContain('Main: Report, Subflow Lib: command, ');
    expect(api.deletePoint).not.toHaveBeenCalled();
    fireEvent.click(button);
    await waitFor(() => expect(api.deletePoint).toHaveBeenCalledWith('room/temp'));
  });

  it('reads the values again without disturbing an open edit', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    render(<PointsPanel onOpen={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Edit temp' }));
    fireEvent.change(await screen.findByLabelText('Unit'), { target: { value: 'K' } });
    api.fetchPoints.mockResolvedValue([point('room/temp', { value: 30 })]);
    await act(() => vi.advanceTimersByTimeAsync(POINTS_POLL_MS + 100));
    expect(screen.getByTestId('points-value')).toHaveTextContent('30 °C');
    expect(screen.getByLabelText('Unit')).toHaveValue('K');
    expect(api.fetchPointUsage).toHaveBeenCalledTimes(1);
  });

  it('has the same strings in both languages', () => {
    for (const part of ['pointsPanel', 'versions', 'project', 'point'] as const) expect(Object.keys(de[part]).sort()).toEqual(Object.keys(en[part]).sort());
  });
});
