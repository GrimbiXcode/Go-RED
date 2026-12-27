import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchFleet: vi.fn(), fetchHub: vi.fn(), inviteServer: vi.fn(), removeServer: vi.fn(), joinHub: vi.fn(), leaveHub: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { FleetDialog, matchesServer } from '../components/FleetDialog';
import { useAccessStore } from '../lib/access';
import { ApiError } from '../utils/api';
import type { Access, FleetServer, FleetStatus } from '../types/generated';

const status = (patch: Partial<FleetStatus> = {}): FleetStatus => ({
  variant: 'industrial',
  os: 'linux',
  arch: 'arm64',
  started: '2026-12-01T08:00:00Z',
  ready: true,
  flows: [
    { id: 'a', name: 'Press', status: 'running' },
    { id: 'b', name: 'Test', status: 'draft' },
  ],
  faults: [],
  queued: 0,
  failed: 0,
  ...patch,
});
const server = (patch: Partial<FleetServer> = {}): FleetServer => ({
  id: 'id-1',
  name: 'Line 1',
  labels: { plant: 'north' },
  version: '2.0',
  joined: '2026-12-01T08:00:00Z',
  online: true,
  since: '2026-12-02T08:00:00Z',
  stopped: false,
  twice: false,
  status: status(),
  ...patch,
});
const open = () => render(<FleetDialog onClose={() => undefined} />);
const rows = () => screen.findAllByTestId('fleet-server');

beforeEach(() => {
  api.fetchFleet.mockReset().mockResolvedValue({ logins: true, servers: [] });
  api.fetchHub.mockReset().mockResolvedValue({ url: '', connected: false });
  for (const mock of [api.inviteServer, api.removeServer, api.joinHub, api.leaveHub]) mock.mockReset();
});
afterEach(() => useAccessStore.setState({ access: null }));

describe('FleetDialog', () => {
  it('shows how the servers are and finds them', async () => {
    api.fetchFleet.mockResolvedValue({
      logins: true,
      servers: [
        server(),
        server({ id: 'id-2', name: 'Line 2', labels: { plant: 'south' }, twice: true, status: status({ ready: false, failed: 2, faults: [{ flow: 'a', node: 'PLC', topic: 'oven', text: 'too hot', critical: true, since: '2026-12-02T08:00:00Z' }] }) }),
        server({ id: 'id-3', name: 'Line 3', online: false, status: undefined }),
        server({ id: 'id-4', name: 'Line 4', online: false, stopped: true }),
        server({ id: 'id-5', name: '', online: false, since: undefined, version: '', status: undefined }),
      ],
    });
    open();
    const all = await rows();
    expect(all.map((row) => row.dataset.state)).toEqual(['online', 'online', 'offline', 'stopped', 'never']);
    expect(screen.getByText('2 of 5 online')).toBeInTheDocument();
    expect(all[0]).toHaveTextContent('1 of 2 flows running');
    expect(all[1]).toHaveTextContent('Not ready');
    expect(all[1]).toHaveTextContent('PLC: oven: too hot');
    expect(all[1]).toHaveTextContent('2 failed messages');
    expect(all[1]).toHaveTextContent('same identity');
    expect(all[3]).not.toHaveTextContent('flows running');
    expect(all[4]).toHaveTextContent('id-5');

    fireEvent.click(screen.getByRole('button', { name: 'Details of Line 1' }));
    expect(within(all[0]).getByTestId('fleet-details')).toHaveTextContent('linux/arm64, industrial');
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'PLANT=south line' } });
    expect((await rows()).map((row) => row.textContent)).toEqual([expect.stringContaining('Line 2')]);
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'nothing' } });
    expect(screen.getByText('No server matches.')).toBeInTheDocument();
  });

  it('matches every word', () => {
    expect(matchesServer(server(), '')).toBe(true);
    expect(matchesServer(server(), ' line  plant=north ')).toBe(true);
    expect(matchesServer(server(), 'line plant=south')).toBe(false);
  });

  it('makes a code and removes a server after a question', async () => {
    api.fetchFleet.mockResolvedValueOnce({ logins: true, servers: [server()] });
    api.inviteServer.mockResolvedValue({ code: 'ABCD-EFGH-JKLM', expires: '2026-12-02T08:00:00Z' });
    api.removeServer.mockResolvedValue(undefined);
    open();
    fireEvent.click(await screen.findByRole('button', { name: 'Add a server' }));
    expect(await screen.findByTestId('fleet-invitation')).toHaveTextContent('ABCD-EFGH-JKLM');
    fireEvent.click(screen.getByRole('button', { name: 'Remove Line 1' }));
    expect(api.removeServer).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Really remove?' }));
    await waitFor(() => expect(screen.queryByTestId('fleet-server')).toBeNull());
    expect(api.removeServer).toHaveBeenCalledWith('id-1');
  });

  it('explains a server without logins and hides what is not allowed', async () => {
    api.fetchFleet.mockResolvedValueOnce({ logins: false, servers: [] });
    const { unmount } = open();
    expect(await screen.findByText(/has no logins/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Add a server' })).toBeNull();
    unmount();

    useAccessStore.setState({ access: { edit: false, editor: true, dashboards: [] } as unknown as Access });
    api.fetchFleet.mockResolvedValue({ logins: true, servers: [server()] });
    open();
    await rows();
    expect(screen.queryByRole('button', { name: 'Add a server' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Remove Line 1' })).toBeNull();
    fireEvent.click(screen.getByRole('tab', { name: 'Hub of this server' }));
    expect(screen.getByText('This server does not report to a hub.')).toBeInTheDocument();
  });

  it('joins a hub and leaves it', async () => {
    open();
    fireEvent.click(await screen.findByRole('tab', { name: 'Hub of this server' }));
    const join = await screen.findByRole('button', { name: 'Join' });
    expect(join).toBeDisabled();
    fireEvent.change(screen.getByLabelText(/Address of the hub/), { target: { value: ' https://hub ' } });
    fireEvent.change(screen.getByLabelText(/^Code/), { target: { value: 'abcd-efgh-jklm' } });
    api.joinHub.mockRejectedValueOnce(new ApiError('x', 502, 'untrusted'));
    fireEvent.click(join);
    expect(await screen.findByRole('alert')).toHaveTextContent('Enter its CA certificate below');

    const link = { url: 'https://hub', connected: false };
    api.joinHub.mockResolvedValue(link);
    api.fetchHub.mockResolvedValue(link);
    fireEvent.click(screen.getByRole('button', { name: 'Join' }));
    expect(await screen.findByTestId('hub-link')).toHaveTextContent('Connecting');
    expect(api.joinHub).toHaveBeenLastCalledWith({ url: 'https://hub', code: 'abcd-efgh-jklm', ca: undefined });

    api.leaveHub.mockResolvedValue({ told: false });
    fireEvent.click(screen.getByRole('button', { name: 'Leave the hub' }));
    expect(api.leaveHub).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Really leave?' }));
    expect(await screen.findByText(/still lists this server/)).toBeInTheDocument();
  });

  it('opens on the hub of a server without a fleet and says what is wrong', async () => {
    api.fetchHub.mockResolvedValue({ url: 'https://hub', connected: false, problem: 'rejected' });
    open();
    expect(await screen.findByTestId('hub-link')).toHaveTextContent('no longer knows this server');
  });
});
