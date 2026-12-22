import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchVersions: vi.fn(), fetchVersion: vi.fn(), saveVersion: vi.fn(), restoreVersion: vi.fn(), fetchFlows: vi.fn(), fetchFlow: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { ApiError } from '../utils/api';
import { VersionsDialog } from '../components/VersionsDialog';
import { useFlowStore } from '../store/flowStore';
import { useNotificationStore } from '../store/notificationStore';
import { useProjectStore } from '../store/projectStore';

const flow = (id: string, name: string, code: string) => ({ id, name, nodes: { a: { id: 'a', type: 'function', name: 'Calc', position: { x: 0, y: 0 }, config: { code }, disabled: false } }, connections: [], config: { maxConcurrency: 0, environment: {} } });
const content: Record<string, object> = {
  h1: { flows: [flow('f', 'Main', 'one')], subflows: [] },
  h2: { flows: [flow('f', 'Main', 'two'), flow('g', 'Extra', 'x')], subflows: [] },
  current: { flows: [flow('f', 'Main', 'three')], subflows: [] },
};
const versions = [
  { hash: 'h2', parent: 'h1', message: 'second', author: 'ada', time: '2026-01-02T00:00:00Z' },
  { hash: 'h1', message: 'first', author: 'ada', time: '2026-01-01T00:00:00Z' },
];

beforeEach(() => {
  vi.clearAllMocks();
  vi.spyOn(window, 'confirm').mockReturnValue(true);
  api.fetchVersions.mockResolvedValue(versions);
  api.fetchVersion.mockImplementation(async (id: string) => content[id]);
  api.saveVersion.mockReset().mockResolvedValue({});
  api.fetchFlows.mockResolvedValue([]);
  api.fetchFlow.mockRejectedValue(new ApiError('not found', 404));
  useFlowStore.setState({ flow: null, subflow: null, editVersion: 0, savedVersion: 0 });
  useProjectStore.setState({ versions: null, more: false });
});

describe('VersionsDialog', () => {
  it('compares the current state with the last version and saves a new one', async () => {
    render(<VersionsDialog onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getAllByTestId('version-item')).toHaveLength(2));
    fireEvent.click(screen.getByRole('button', { name: /Main/ }));
    expect(screen.getByTestId('flow-diff')).toHaveTextContent('two → three');
    const save = screen.getByRole('button', { name: 'Save version' });
    fireEvent.change(screen.getByLabelText('What changed?'), { target: { value: ' third ' } });
    fireEvent.click(save);
    await waitFor(() => expect(api.saveVersion).toHaveBeenCalledWith('third'));
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);
    await waitFor(() => expect(api.saveVersion).toHaveBeenLastCalledWith('Extra, Main'));
  });

  it('shows what a version changed, or how it differs from now, and restores from it', async () => {
    render(<VersionsDialog onClose={vi.fn()} />);
    fireEvent.click((await screen.findAllByTestId('version'))[0]);
    await waitFor(() => expect(screen.getByRole('button', { name: /Extra/ })).toHaveTextContent('added'));
    fireEvent.click(screen.getByLabelText('Compare with the current state'));
    await waitFor(() => expect(screen.getByRole('button', { name: /Extra/ })).toHaveTextContent('removed'));
    fireEvent.click(screen.getAllByRole('button', { name: 'Restore' })[0]);
    await waitFor(() => expect(api.restoreVersion).toHaveBeenCalledWith({ version: 'h2', kind: 'flow', id: 'g' }));
    expect(api.saveVersion).toHaveBeenCalledWith('Before restoring "Extra"');
    expect(window.confirm).not.toHaveBeenCalled();
  });

  it('restores nothing when the current state cannot be saved, unless it is saved already', async () => {
    render(<VersionsDialog onClose={vi.fn()} />);
    const restore = await screen.findAllByRole('button', { name: 'Restore' });
    api.saveVersion.mockRejectedValueOnce(new ApiError('disk full', 500));
    fireEvent.click(restore[0]);
    await waitFor(() => expect(useNotificationStore.getState().toasts.map((toast) => toast.message).join()).toContain('disk full'));
    expect(api.restoreVersion).not.toHaveBeenCalled();
    api.saveVersion.mockRejectedValueOnce(new ApiError('nothing changed', 409));
    fireEvent.click((await screen.findAllByRole('button', { name: 'Restore' }))[0]);
    await waitFor(() => expect(api.restoreVersion).toHaveBeenCalledTimes(1));
  });

  it('asks when nodes with secrets would go away', async () => {
    const secret = flow('f', 'Main', 'three');
    api.fetchFlow.mockResolvedValue({ ...secret, nodes: { ...secret.nodes, b: { id: 'b', type: 'mqtt-broker', name: '', position: { x: 0, y: 0 }, config: { password: '__PWRD__' }, disabled: false } } });
    vi.mocked(window.confirm).mockReturnValue(false);
    render(<VersionsDialog onClose={vi.fn()} />);
    const item = (await screen.findAllByTestId('version-item')).find((element) => element.textContent?.includes('Main'))!;
    fireEvent.click(within(item).getByRole('button', { name: 'Restore' }));
    await waitFor(() => expect(window.confirm).toHaveBeenCalledWith(expect.stringContaining('passwords')));
    expect(api.saveVersion).not.toHaveBeenCalled();
    expect(api.restoreVersion).not.toHaveBeenCalled();
  });

  it('lists dashboards and data points that differ and restores a dashboard', async () => {
    const board = (name: string, revision: number, size = 'small') => ({ id: 'home', name, revision, sections: [{ id: 's', name: 'A', tiles: [{ id: 't', point: 'p', size }] }] });
    const same = (revision: number) => ({ ...board('Same', revision), id: 'same' });
    const point = (unit: string) => ({ path: 'a/p', kind: 'number', unit, limits: {} });
    const now = { flows: [], subflows: [], dashboards: [board('House', 7, 'wide'), same(3)], points: [point('K')] };
    const before = { flows: [], subflows: [], dashboards: [board('House', 1), same(1)], points: [point('°C')] };
    api.fetchVersion.mockImplementation(async (id: string) => (id === 'current' ? now : before));
    render(<VersionsDialog onClose={vi.fn()} />);
    const item = await screen.findByTestId('version-dashboard');
    expect(item).toHaveTextContent('Dashboard House');
    expect(screen.getByTestId('version-points')).toHaveTextContent('1 data point differsa/p');
    expect(screen.getByRole('button', { name: 'Save version' })).toBeEnabled();
    fireEvent.click(screen.getByRole('button', { name: 'Restore' }));
    await waitFor(() => expect(api.restoreVersion).toHaveBeenCalledWith({ version: 'h2', kind: 'dashboard', id: 'home' }));
  });

  it('compares only after pending edits are saved, also when it is opened again', async () => {
    useProjectStore.setState({ versions });
    let saved = () => {};
    const { flushSave } = useFlowStore.getState();
    useFlowStore.setState({ flushSave: () => new Promise<void>((resolve) => (saved = resolve)) });
    try {
      render(<VersionsDialog onClose={vi.fn()} />);
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(api.fetchVersion).not.toHaveBeenCalled();
      saved();
      await waitFor(() => expect(screen.getAllByTestId('version-item')).toHaveLength(2));
    } finally {
      useFlowStore.setState({ flushSave });
    }
  });
});
