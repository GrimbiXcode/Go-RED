import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchDeploys: vi.fn(), fetchDeployState: vi.fn(), fetchDeployed: vi.fn(), rollbackFlow: vi.fn(), fetchFlow: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { DeploysDialog } from '../components/DeploysDialog';
import { useAccessStore } from '../lib/access';
import { __resetFlowStoreForTests, useFlowStore } from '../store/flowStore';
import { ApiError } from '../utils/api';
import type { Flow } from '../types/flow';
import type { Access, FlowDeploy } from '../types/generated';

const flow = (name: string, patch: Partial<Flow> = {}): Flow =>
  ({
    id: 'f',
    name: 'Line 1',
    description: '',
    status: 'running',
    nodes: { a: { id: 'a', type: 'debug', name, position: { x: 0, y: 0 }, config: {} } },
    connections: [],
    createdAt: '2026-01-01T00:00:00Z',
    updatedAt: '2026-01-01T00:00:00Z',
    deployedAt: '2026-01-02T00:00:00Z',
    ...patch,
  }) as Flow;

const list: FlowDeploy[] = [
  { id: 4, time: '2026-01-04T00:00:00Z', kind: 'draft', by: 'ben' },
  { id: 3, time: '2026-01-03T00:00:00Z', kind: 'deploy', by: 'ben', running: true },
  { id: 2, time: '2026-01-02T00:00:00Z', kind: 'deploy', by: 'anna', version: { hash: 'h', message: 'Release 7\nmore', author: 'anna', time: '2026-01-02T00:00:00Z' } as FlowDeploy['version'] },
];

const open = async (current = flow('now')) => {
  useFlowStore.setState({ flow: current, selectedFlowId: 'f' });
  const onClose = vi.fn();
  render(<DeploysDialog flow={current} onClose={onClose} />);
  await waitFor(() => expect(api.fetchDeploys).toHaveBeenCalledWith('f'));
  return onClose;
};

beforeEach(() => {
  __resetFlowStoreForTests();
  useAccessStore.setState({ access: null });
  api.fetchDeploys.mockReset().mockResolvedValue(list);
  api.fetchDeployed.mockReset().mockResolvedValue({ flow: flow('now') });
  api.fetchDeployState.mockReset().mockImplementation(async (_flow: string, id: number) => ({
    deploy: list.find((d) => d.id === id),
    flow: flow(id === 3 ? 'now' : `state ${id}`),
    dependencies:
      id === 2
        ? [
            { key: 'subflow:s', kind: 'subflow', id: 's', name: 'Scale', usedBy: ['Line 2'] },
            { key: 'node:b', kind: 'shared', id: 'b', name: 'Broker', missing: true, usedBy: [] },
            { key: 'node:c', kind: 'shared', id: 'c', name: 'Database', usedBy: [] },
          ]
        : [],
  }));
  api.rollbackFlow.mockReset().mockResolvedValue({ status: 'running' });
  api.fetchFlow.mockReset().mockResolvedValue(flow('state 2'));
});

describe('DeploysDialog', () => {
  it('offers the deploy before the running one and restores what no other flow uses', async () => {
    const onClose = await open();
    const entries = await screen.findAllByTestId('deploy-entry');
    expect(entries[2]).toHaveAttribute('aria-pressed', 'true');
    expect(entries[1]).toHaveTextContent('running');
    expect(entries[2]).toHaveTextContent('anna');
    expect(entries[2]).toHaveTextContent('Version: Release 7');

    const scale = await screen.findByRole('checkbox', { name: /Scale.*also used by Line 2/ });
    expect(scale).not.toBeChecked();
    expect(screen.getByRole('checkbox', { name: /Broker.*deleted/ })).toBeChecked();
    expect(screen.getByRole('checkbox', { name: /Broker/ })).toBeDisabled();
    expect(screen.getByRole('checkbox', { name: /Database/ })).toBeChecked();

    fireEvent.click(scale);
    fireEvent.click(screen.getByRole('checkbox', { name: /Database/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Go back to this state' }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(api.rollbackFlow).toHaveBeenCalledWith('f', { deploy: 2, restore: ['node:b', 'subflow:s'], mode: 'full' });
    expect(useFlowStore.getState().flow?.nodes.a.name).toBe('state 2');
  });

  it('takes changes that never ran back as the draft', async () => {
    await open();
    fireEvent.click((await screen.findAllByTestId('deploy-entry'))[0]);
    expect(await screen.findByText('This changes in the draft:')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Use as draft' }));
    await waitFor(() => expect(api.rollbackFlow).toHaveBeenCalledWith('f', expect.objectContaining({ deploy: 4 })));
  });

  it('has nothing to go back to in the running state', async () => {
    await open();
    fireEvent.click((await screen.findAllByTestId('deploy-entry'))[1]);
    expect(await screen.findByText('The flow is the same as the one running now.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Undo changes since this deploy' })).toBeDisabled();
  });

  it('says why it failed and stays open', async () => {
    api.rollbackFlow.mockRejectedValue(new ApiError('port in use', 500));
    const onClose = await open();
    await screen.findByRole('checkbox', { name: /Scale/ });
    fireEvent.click(screen.getByRole('button', { name: 'Go back to this state' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('port in use');
    expect(onClose).not.toHaveBeenCalled();
  });

  it('compares with the draft when nothing runs, and only shows without the right to edit', async () => {
    useAccessStore.setState({ access: { edit: false, editor: true, dashboards: [] } as unknown as Access });
    api.fetchDeployed.mockRejectedValue(new ApiError('not deployed', 409));
    await open(flow('now', { status: 'draft' }));
    expect(await screen.findByText('This differs from the current draft:')).toBeInTheDocument();
    expect(within(screen.getByTestId('deploys-dialog')).queryByRole('button', { name: /Go back/ })).not.toBeInTheDocument();
  });
});
