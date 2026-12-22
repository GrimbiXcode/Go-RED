import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchVersions: vi.fn(), fetchVersion: vi.fn(), saveVersion: vi.fn(), restoreVersion: vi.fn(), fetchFlows: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { VersionsDialog } from '../components/VersionsDialog';
import { useFlowStore } from '../store/flowStore';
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
  api.fetchFlows.mockResolvedValue([]);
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
    expect(save).toBeDisabled();
    fireEvent.change(screen.getByLabelText('What changed?'), { target: { value: ' third ' } });
    fireEvent.click(save);
    await waitFor(() => expect(api.saveVersion).toHaveBeenCalledWith('third'));
  });

  it('shows what a version changed, or how it differs from now, and restores from it', async () => {
    render(<VersionsDialog onClose={vi.fn()} />);
    fireEvent.click((await screen.findAllByTestId('version'))[0]);
    await waitFor(() => expect(screen.getByRole('button', { name: /Extra/ })).toHaveTextContent('added'));
    fireEvent.click(screen.getByLabelText('Compare with the current state'));
    await waitFor(() => expect(screen.getByRole('button', { name: /Extra/ })).toHaveTextContent('removed'));
    fireEvent.click(screen.getAllByRole('button', { name: 'Restore' })[0]);
    await waitFor(() => expect(api.restoreVersion).toHaveBeenCalledWith({ version: 'h2', kind: 'flow', id: 'g' }));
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
    expect(screen.getByText(/visible at once/)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('What changed?'), { target: { value: 'x' } });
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
