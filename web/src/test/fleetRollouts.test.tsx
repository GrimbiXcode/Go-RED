import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchRollouts: vi.fn(), createRollout: vi.fn(), rolloutAction: vi.fn(), fetchFlows: vi.fn(), fetchVersions: vi.fn(), fetchVersion: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { FleetRollouts } from '../components/FleetRollouts';
import { useAccessStore } from '../lib/access';
import { parseStages } from '../lib/fleet';
import { ApiError } from '../utils/api';
import type { Access, FleetServer, Rollout } from '../types/generated';

const server = (id: string, patch: { online?: boolean; allowed?: boolean; plant?: string } = {}) =>
  ({ id, name: `Line ${id}`, labels: { plant: patch.plant ?? 'north' }, online: patch.online ?? true, status: { allow: { log: false, debug: false, rollout: patch.allowed ?? true } } }) as unknown as FleetServer;
const rollout = (patch: Partial<Rollout> = {}): Rollout => ({
  id: 'r1',
  name: 'July',
  by: 'ada',
  created: '2026-12-01T08:00:00Z',
  flows: [{ id: 'press', name: 'Press' }],
  secrets: [],
  state: 'running',
  since: '2026-12-01T08:00:00Z',
  stage: 0,
  goal: 1,
  stages: [{ count: 1 }],
  minutes: 10,
  maxErrors: 10,
  pause: false,
  undoAll: false,
  overwrite: false,
  targets: [
    { id: '1', name: 'Line 1', state: 'trial' },
    { id: '2', name: 'Line 2', state: 'waiting' },
  ],
  actions: ['stop', 'undo'],
  ...patch,
});
const open = (servers: FleetServer[]) => render(<FleetRollouts servers={servers} onDirty={() => undefined} />);

beforeEach(() => {
  for (const mock of Object.values(api)) mock.mockReset();
  api.fetchRollouts.mockResolvedValue({ approval: false, rollouts: [] });
  api.fetchFlows.mockResolvedValue([
    { id: 'press', name: 'Press' },
    { id: 'oven', name: 'Oven' },
  ]);
  api.fetchVersions.mockRejectedValue(new ApiError('no project', 503));
});
afterEach(() => useAccessStore.setState({ access: null }));

describe('parseStages', () => {
  it('reads numbers, then percentages, that grow', () => {
    expect(parseStages('1, 10 %,50%')).toEqual([{ count: 1 }, { percent: 10 }, { percent: 50 }]);
    expect(parseStages(' ')).toEqual([]);
    for (const wrong of ['0', 'x', '1,,2', '2, 2', '10 %, 5', '20 %, 10 %', '101 %', '-1', Array.from({ length: 11 }, (_, i) => i + 1).join(',')]) expect(parseStages(wrong), wrong).toBeNull();
  });
});

describe('FleetRollouts', () => {
  it('makes a rollout to the chosen servers', async () => {
    open([server('1'), server('2', { allowed: false }), server('3', { plant: 'south', online: false })]);
    fireEvent.click(await screen.findByRole('button', { name: 'New rollout' }));
    const start = screen.getByRole('button', { name: 'Start' });
    expect(start).toBeDisabled();
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: ' July ' } });
    fireEvent.click(await screen.findByLabelText('Oven'));
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'plant=north' } });
    expect(screen.queryByLabelText(/Line 3/)).toBeNull();
    expect(screen.getByLabelText(/Line 2/).closest('label')).toHaveTextContent('Does not allow rollouts');
    fireEvent.click(screen.getByRole('button', { name: 'Select all shown' }));
    expect(screen.getByText('2 selected')).toBeInTheDocument();
    fireEvent.click(screen.getByLabelText(/Line 2/));
    fireEvent.change(screen.getByLabelText(/^Stages/), { target: { value: '5, 5' } });
    expect(start).toBeDisabled();
    fireEvent.change(screen.getByLabelText(/^Stages/), { target: { value: '1, 50 %' } });
    fireEvent.change(screen.getByLabelText(/^Errors allowed/), { target: { value: '' } });
    fireEvent.click(screen.getByLabelText('Wait for me after each stage'));
    api.createRollout.mockRejectedValueOnce(new ApiError('x', 409, 'busy'));
    fireEvent.click(start);
    expect(await screen.findByRole('alert')).toHaveTextContent('still in another rollout');
    api.createRollout.mockResolvedValue(rollout());
    api.fetchRollouts.mockResolvedValue({ approval: false, rollouts: [rollout()] });
    fireEvent.click(start);
    expect(await screen.findByTestId('rollout')).toHaveTextContent('July');
    expect(api.createRollout).toHaveBeenLastCalledWith({ name: 'July', flows: ['oven'], servers: ['1'], version: undefined, stages: [{ count: 1 }, { percent: 50 }], minutes: 10, maxErrors: -1, pause: true, undoAll: false, overwrite: false });
  });

  it('offers the flows of a version', async () => {
    api.fetchVersions.mockResolvedValue([{ hash: 'abcdef123', message: 'Old', author: 'ada', time: '' }]);
    api.fetchVersion.mockResolvedValue({
      flows: [
        { id: 'press', name: 'Press' },
        { id: '_shared', name: '' },
      ],
    });
    open([server('1')]);
    fireEvent.click(await screen.findByRole('button', { name: 'New rollout' }));
    fireEvent.click(await screen.findByLabelText('Oven'));
    fireEvent.change(await screen.findByLabelText('State of the flows'), { target: { value: 'abcdef123' } });
    await waitFor(() => expect(screen.queryByLabelText('Oven')).toBeNull());
    expect(await screen.findByLabelText('Press')).not.toBeChecked();
    expect(screen.queryByLabelText('_shared')).toBeNull();
  });

  it('shows how it goes and asks before it undoes', async () => {
    api.fetchRollouts.mockResolvedValue({
      approval: true,
      rollouts: [
        rollout({ secrets: ['Broker'] }),
        rollout({ id: 'r0', name: 'June', state: 'stopped', targets: [{ id: '1', name: 'Line 1', state: 'undone', reason: 'trouble', text: 'too hot' }], actions: ['retry', 'continue', 'end'] }),
        rollout({ id: 'r-', name: 'May', state: 'done', actions: ['undo'] }),
      ],
    });
    open([server('1'), server('2', { allowed: false })]);
    const cards = await screen.findAllByTestId('rollout');
    expect(cards[0]).toHaveTextContent('0 of 2 servers done · Stage 1: 1 server');
    expect(cards[0]).toHaveTextContent('Set them on each server for: Broker');
    expect(within(cards[0]).getAllByTestId('rollout-target')[1]).toHaveTextContent('Waiting · Does not allow rollouts');
    expect(cards[1]).toHaveTextContent('Put back · something went wrong · too hot');
    expect(within(cards[2]).queryByRole('button', { name: 'Undo on all servers' })).toBeNull();

    fireEvent.click(within(cards[0]).getByRole('button', { name: 'Undo on all servers' }));
    expect(api.rolloutAction).not.toHaveBeenCalled();
    api.rolloutAction.mockResolvedValueOnce(rollout({ state: 'undoing', actions: ['end'] }));
    fireEvent.click(within(cards[0]).getByRole('button', { name: 'Really undo?' }));
    await waitFor(() => expect(cards[0]).toHaveTextContent('Being undone'));
    expect(api.rolloutAction).toHaveBeenCalledWith('r1', 'undo');
    api.rolloutAction.mockRejectedValueOnce(new ApiError('x', 409, 'action'));
    fireEvent.click(within(cards[1]).getByRole('button', { name: 'Try failed servers again' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('the rollout went on');
  });

  it('only lets administrators decide', async () => {
    useAccessStore.setState({ access: { edit: false, editor: true, dashboards: [] } as unknown as Access });
    api.fetchRollouts.mockResolvedValue({ approval: false, rollouts: [rollout()] });
    open([server('1')]);
    await screen.findByTestId('rollout');
    expect(screen.queryByRole('button', { name: 'New rollout' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Stop' })).toBeNull();
  });
});
