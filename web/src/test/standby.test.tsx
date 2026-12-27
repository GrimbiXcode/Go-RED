import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({
  fetchFleet: vi.fn(),
  fetchHub: vi.fn(),
  fetchStandby: vi.fn(),
  fetchStandbyGroups: vi.fn(),
  createStandbyGroup: vi.fn(),
  switchStandby: vi.fn(),
  deleteStandbyGroup: vi.fn(),
  changeHubAccess: vi.fn(),
  leaveHub: vi.fn(),
}));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { FleetDialog } from '../components/FleetDialog';
import { StandbyHint } from '../components/StandbyHint';
import { standbyDifferences } from '../lib/fleet';
import { useAccessStore } from '../lib/access';
import { useStandbyStore } from '../store/standbyStore';
import { ApiError } from '../utils/api';
import type { Access, FleetServer, StandbyGroup } from '../types/generated';

const server = (id: string, name: string, hash = 'x', patch: Partial<FleetServer> = {}, allow = true): FleetServer => ({
  id,
  name,
  labels: {},
  version: '2.0',
  joined: '2026-12-01T08:00:00Z',
  online: true,
  stopped: false,
  twice: false,
  status: {
    variant: 'industrial',
    os: 'linux',
    arch: 'arm64',
    started: '2026-12-01T08:00:00Z',
    ready: true,
    flows: [{ id: 'press', name: 'Press', status: 'running', hash }],
    faults: [],
    queued: 0,
    failed: 0,
    allow: { log: false, debug: false, rollout: false, standby: allow },
  },
  ...patch,
});
const group: StandbyGroup = { id: 'g', name: 'Hall 1', created: '2026-12-01T08:00:00Z', servers: ['a', 'b'], seconds: 30, takeover: 45, holder: 'a', since: '2026-12-01T08:00:00Z', lost: false };
const link = { url: 'https://hub', connected: true, allow: { log: false, debug: false, rollout: false, standby: true } };
const open = async (tab: string) => {
  render(<FleetDialog onClose={() => undefined} />);
  fireEvent.click(await screen.findByRole('tab', { name: tab }));
};

beforeEach(() => {
  for (const mock of Object.values(api)) mock.mockReset().mockResolvedValue(undefined);
  api.fetchFleet.mockResolvedValue({ logins: true, servers: [server('a', 'Line A'), server('b', 'Line B'), server('c', 'Line C', 'x', {}, false), server('d', 'Line D', 'x', { online: false })] });
  api.fetchHub.mockResolvedValue(link);
  api.fetchStandbyGroups.mockResolvedValue({ groups: [group] });
  api.fetchStandby.mockResolvedValue({ held: false, active: true });
});
afterEach(() => {
  useAccessStore.setState({ access: null });
  useStandbyStore.setState({ standby: null });
});

describe('standby groups on the hub', () => {
  it('shows who is active and switches after a second click', async () => {
    await open('Standby');
    const members = await screen.findAllByTestId('standby-member');
    expect(members.map((m) => m.dataset.state)).toEqual(['active', 'reserve']);
    expect(screen.queryByText(/do not run the same/)).toBeNull();
    fireEvent.click(within(members[1]).getByRole('button', { name: 'Make Line B active' }));
    expect(api.switchStandby).not.toHaveBeenCalled();
    fireEvent.click(within(members[1]).getByRole('button', { name: 'Really switch?' }));
    await waitFor(() => expect(api.switchStandby).toHaveBeenCalledWith('g', 'b'));
  });

  it('warns if nobody is active, one left or the flows differ', async () => {
    api.fetchFleet.mockResolvedValue({ logins: true, servers: [server('a', 'Line A'), server('b', 'Line B', 'other')] });
    api.fetchStandbyGroups.mockResolvedValue({ groups: [{ ...group, lost: true }, { ...group, id: 'h', name: 'Hall 2', holder: undefined, alone: 'a', servers: ['b'] }] });
    await open('Standby');
    const [first, second] = await screen.findAllByTestId('standby-group');
    expect(first).toHaveTextContent('No server is active.');
    expect(first).toHaveTextContent('Different: Press');
    expect(second).toHaveTextContent('Line A left the group');
  });

  it('makes a group of servers that allow it', async () => {
    api.fetchStandbyGroups.mockResolvedValue({ groups: [] });
    api.createStandbyGroup.mockRejectedValueOnce(new ApiError('x', 409, 'taken')).mockResolvedValue(group);
    await open('Standby');
    fireEvent.click(await screen.findByRole('button', { name: 'New standby group' }));
    expect(screen.getByRole('checkbox', { name: /Line C/ })).toBeDisabled();
    expect(screen.getByRole('checkbox', { name: /Line D/ })).toBeDisabled();
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: ' Hall 1 ' } });
    fireEvent.click(screen.getByRole('checkbox', { name: 'Line A' }));
    expect(screen.getByRole('button', { name: 'Create' })).toBeDisabled();
    fireEvent.click(screen.getByRole('checkbox', { name: 'Line B' }));
    fireEvent.change(screen.getByLabelText(/Active first/), { target: { value: 'b' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    expect(await screen.findByText('One of the servers is in a standby group already.')).toBeInTheDocument();
    expect(api.createStandbyGroup).toHaveBeenCalledWith({ name: 'Hall 1', servers: ['a', 'b'], active: 'b', seconds: 30 });
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    await waitFor(() => expect(screen.queryByTestId('standby-form')).toBeNull());
  });

  it('only shows them to others than administrators', async () => {
    useAccessStore.setState({ access: { permission: 'read' } as unknown as Access });
    await open('Standby');
    expect(await screen.findAllByTestId('standby-member')).toHaveLength(2);
    expect(screen.queryByRole('button', { name: /active|Delete|New/ })).toBeNull();
  });

  it('compares what the servers run', () => {
    expect(standbyDifferences(group, [server('a', 'A'), server('b', 'B')])).toEqual([]);
    expect(standbyDifferences(group, [server('a', 'A'), server('b', 'B', '')])).toEqual(['Press']);
    expect(standbyDifferences(group, [server('a', 'A'), server('b', 'B', 'x', { status: undefined })])).toEqual([]);
  });
});

describe('a server of a standby group', () => {
  it('says so in the status bar', () => {
    const { container } = render(<StandbyHint />);
    expect(container).toBeEmptyDOMElement();
    act(() => useStandbyStore.getState().apply({ held: true, active: true, group: 'Hall 1' }));
    expect(screen.getByTestId('standby')).toHaveTextContent('Active server');
    act(() => useStandbyStore.getState().apply({ held: true, active: false, group: 'Hall 1', holder: 'Line A', reason: 'reserve' }));
    expect(screen.getByTestId('standby')).toHaveTextContent('Reserve: the flows wait here');
    expect(screen.getByTestId('standby').title).toContain('The flows run on Line A,');
    act(() => useStandbyStore.getState().apply({ held: true, active: false, group: 'Hall 1', reason: 'hub' }));
    expect(screen.getByTestId('standby')).toHaveTextContent('The flows are stopped here');
  });

  it('runs its flows by itself only after a warning', async () => {
    useStandbyStore.setState({ standby: { held: true, active: false, group: 'Hall 1', reason: 'hub' } });
    api.changeHubAccess.mockResolvedValue({ ...link, allow: { ...link.allow, standby: false } });
    await open('Hub of this server');
    fireEvent.click(await screen.findByRole('checkbox', { name: /Decide whether the flows run here/ }));
    expect(api.changeHubAccess).not.toHaveBeenCalled();
    expect(screen.getByRole('alert')).toHaveTextContent('Both would write to the same machines.');
    fireEvent.click(screen.getByRole('button', { name: 'Run them here' }));
    await waitFor(() => expect(useStandbyStore.getState().standby?.held).toBe(false));
    expect(api.changeHubAccess).toHaveBeenCalledWith({ log: false, debug: false, rollout: false, standby: false }, true);
  });

  it('leaves its hub on its own', async () => {
    useStandbyStore.setState({ standby: { held: true, active: true, group: 'Hall 1' } });
    api.leaveHub.mockResolvedValue({ told: true });
    await open('Hub of this server');
    fireEvent.click(await screen.findByRole('button', { name: 'Leave the hub' }));
    expect(screen.getByText(/Both would write/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Really leave?' }));
    await waitFor(() => expect(api.leaveHub).toHaveBeenCalledWith(true));
  });
});
