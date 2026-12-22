import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import '../i18n';
import i18n from 'i18next';
import { authEn } from '../i18n/auth';
import { dashboardEn } from '../i18n/dashboard';
import { DevicesDialog } from '../components/DevicesDialog';
import { TokenPrompt } from '../components/TokenPrompt';
import { DashboardApp } from '../dashboard/DashboardApp';
import { applyMessage } from '../dashboard/live';
import { Pairing } from '../dashboard/Pairing';
import { clearToken, getToken, getUser, useAuthStore } from '../lib/auth';
import { leaveEditorIfClosed } from '../lib/access';
import type { Access, PointState } from '../types/generated';

class FakeSocket {
  close = vi.fn();
}

const LAMP: PointState = {
  path: 'lamp',
  name: 'Lamp',
  kind: 'boolean',
  value: true,
  updatedAt: new Date().toISOString(),
  staleAfter: 0,
  level: 'normal',
  active: true,
  listening: true,
  defined: true,
  definition: { path: 'lamp', kind: 'boolean', limits: {}, control: { kind: 'switch' } },
};

/** What the fake server answers, by method and address without the query. */
let answers: Record<string, (body: any) => [number, unknown]>;
let requests: { key: string; body: any }[];

const access = (patch: Partial<Access>) => () => [200, { editor: false, edit: false, dashboards: [], ...patch }] as [number, unknown];
const connected = () =>
  act(() =>
    applyMessage({ type: 'snapshot', serverTime: new Date().toISOString(), dashboard: { id: 'home', name: '', revision: 1, sections: [{ id: 's', name: 'S', tiles: [{ id: 't', point: 'lamp', size: 'small' }] }] }, points: [LAMP] })
  );

beforeEach(() => {
  i18n.addResourceBundle('en', 'translation', { auth: authEn, dashboard: dashboardEn }, true, true);
  clearToken();
  useAuthStore.setState({ required: false, optional: false });
  answers = {};
  requests = [];
  vi.stubGlobal('WebSocket', FakeSocket);
  vi.stubGlobal('fetch', async (url: string, init: RequestInit = {}) => {
    const key = `${init.method ?? 'GET'} ${url.split('?')[0]}`;
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : undefined;
    requests.push({ key, body });
    const [status, answer] = answers[key]?.(body) ?? [200, {}];
    return { ok: status < 300, status, statusText: `status ${status}`, json: async () => answer };
  });
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('rights on a dashboard', () => {
  it('shows values instead of controls to somebody who may only look', async () => {
    answers['GET /api/me'] = access({ user: 'guest', dashboards: [{ id: 'home', operate: false }] });
    answers['GET /api/dashboards/home/commands'] = () => [200, [{ value: false, user: 'Wall', at: new Date().toISOString(), status: 'confirmed' }]];
    render(<DashboardApp id="home" />);
    connected();
    expect(await screen.findByText('Sign out')).toBeInTheDocument();
    expect(screen.queryByTestId('tile-control')).not.toBeInTheDocument();
    expect(screen.getByTestId('tile-value')).toHaveTextContent('On');
    expect(screen.queryByText('Open editor')).not.toBeInTheDocument();
    expect(screen.queryByTestId('dashboard-edit')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Lamp' }));
    expect(await screen.findByTestId('command-log')).toHaveTextContent('Off, Wall, 0 sec. ago, confirmed');
    // The path of a point means something to those who build flows.
    expect(screen.queryByText('Data point')).not.toBeInTheDocument();
  });

  it('lets a device operate and offers it nothing else', async () => {
    answers['GET /api/me'] = access({ user: 'Wall', device: true, dashboards: [{ id: 'home', operate: true }] });
    render(<DashboardApp id="home" />);
    connected();
    await waitFor(() => expect(requests.some((r) => r.key === 'GET /api/me')).toBe(true));
    expect(screen.getByRole('switch')).toBeEnabled();
    expect(within(screen.getByRole('navigation')).queryAllByRole('button')).toHaveLength(0);
    expect(within(screen.getByRole('navigation')).queryAllByRole('link')).toHaveLength(0);
  });

  it('says that a dashboard is closed and where the others are', async () => {
    answers['GET /api/dashboards/plant'] = () => [403, {}];
    answers['GET /api/me'] = access({ user: 'guest', dashboards: [{ id: 'garden', name: 'Garden', operate: false }] });
    render(<DashboardApp id="plant" />);
    expect(await screen.findByText('This dashboard is not open to you')).toBeInTheDocument();
    expect(await screen.findByRole('link', { name: 'Garden' })).toHaveAttribute('href', '/d/garden');
  });

  it('says who can help when no dashboard is open', async () => {
    answers['GET /api/dashboards/home'] = () => [403, {}];
    answers['GET /api/me'] = access({ user: 'guest' });
    render(<DashboardApp id="home" />);
    expect(await screen.findByText('An administrator can open one for you.')).toBeInTheDocument();
  });

  it('offers a login that can be refused where none is needed', async () => {
    answers['GET /api/me'] = access({ anonymous: true, dashboards: [{ id: 'home', operate: false }] });
    answers['GET /auth/login'] = () => [200, { type: 'credentials' }];
    render(<DashboardApp id="home" />);
    connected();
    fireEvent.click(await screen.findByText('Sign in'));
    fireEvent.click(await screen.findByText('Cancel'));
    expect(screen.queryByTestId('token-prompt')).not.toBeInTheDocument();
  });

  it('leads from the editor to the dashboard', async () => {
    const go = vi.fn();
    answers['GET /api/me'] = access({ user: 'guest', dashboards: [{ id: 'garden', operate: false }] });
    await leaveEditorIfClosed(go);
    expect(go).toHaveBeenCalledWith('/d/garden');
    go.mockClear();
    answers['GET /api/me'] = access({ anonymous: true, dashboards: [{ id: 'garden', operate: false }] });
    await leaveEditorIfClosed(go);
    expect(useAuthStore.getState().required).toBe(true);
    answers['GET /api/me'] = access({ editor: true });
    await leaveEditorIfClosed(go);
    expect(go).not.toHaveBeenCalled();
  });
});

describe('pairing a device', () => {
  it('shows a code, a new one when it ran out, and takes the token', async () => {
    vi.useFakeTimers();
    window.localStorage.setItem('go-red.user', 'somebody else');
    const codes = ['ABC234', 'XYZ789'];
    let next = 0;
    answers['POST /auth/device'] = () => [200, { code: codes[next], secret: `s${next++}`, expiresIn: 600, interval: 3 }];
    let poll: [number, unknown] = [200, {}];
    answers['POST /auth/device/token'] = () => poll;
    const onDone = vi.fn();
    render(<TokenPrompt onDone={onDone} pairing={Pairing} />);
    const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    act(() => useAuthStore.getState().setRequired(true));
    await pass(0);
    fireEvent.click(screen.getByText('Pair this device'));
    await pass(0);
    expect(screen.getByTestId('pairing-code')).toHaveTextContent('ABC-234');
    await pass(3000);
    poll = [404, {}];
    await pass(3000);
    await pass(10);
    expect(screen.getByTestId('pairing-code')).toHaveTextContent('XYZ-789');
    poll = [503, {}];
    await pass(3000);
    expect(screen.getByRole('status')).toHaveTextContent('Trying again');
    poll = [200, { token: 'device-token' }];
    await pass(10_000);
    expect(requests[requests.length - 1].body).toEqual({ secret: 's1' });
    expect(onDone).toHaveBeenCalledTimes(1);
    expect(getToken()).toBe('device-token');
    expect(getUser()).toBeNull();
  });
});

describe('the devices dialog', () => {
  const wall = { id: 'w', name: 'Wall', created: '2026-01-01T00:00:00Z', dashboards: [{ id: 'home', name: '', operate: true }] };

  it('approves a device with rights for each dashboard', async () => {
    answers['GET /api/devices'] = () => [200, []];
    answers['GET /api/dashboards'] = () => [200, [{ id: 'home', name: '', tiles: 1 }, { id: 'plant', name: 'Plant', tiles: 1 }]];
    answers['POST /api/devices'] = () => [404, { error: 'no' }];
    render(<DevicesDialog onClose={() => undefined} />);
    fireEvent.click(await screen.findByText('Pair a device'));
    const approve = screen.getByRole('button', { name: 'Approve' });
    fireEvent.change(screen.getByLabelText(/Code on the device/), { target: { value: 'abc-234' } });
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Wall' } });
    expect(approve).toBeEnabled(); // the first dashboard is preset to view
    fireEvent.change(screen.getByLabelText('Start dashboard'), { target: { value: 'none' } });
    expect(approve).toBeDisabled();
    fireEvent.change(screen.getByLabelText('Plant'), { target: { value: 'operate' } });
    fireEvent.click(approve);
    expect(await screen.findByRole('alert')).toHaveTextContent('No device is waiting');
    answers['POST /api/devices'] = () => [201, wall];
    answers['GET /api/devices'] = () => [200, [wall]];
    fireEvent.click(approve);
    expect(await screen.findByText('Start dashboard: View and operate')).toBeInTheDocument();
    expect(requests.find((r) => r.key === 'POST /api/devices')!.body).toEqual({ code: 'abc-234', name: 'Wall', dashboards: [{ id: 'plant', operate: true }] });
  });

  it('changes and revokes one', async () => {
    answers['GET /api/devices'] = () => [200, [wall]];
    answers['GET /api/dashboards'] = () => [200, [{ id: 'home', name: 'Home', tiles: 1 }]];
    answers['PUT /api/devices/w'] = () => [200, wall];
    answers['DELETE /api/devices/w'] = () => [204, undefined];
    render(<DevicesDialog onClose={() => undefined} />);
    fireEvent.click(await screen.findByLabelText('Change Wall'));
    fireEvent.change(screen.getByLabelText('Home'), { target: { value: 'view' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    fireEvent.click(await screen.findByLabelText('Revoke Wall'));
    expect(requests.some((r) => r.key.startsWith('DELETE'))).toBe(false);
    fireEvent.click(screen.getByText('Really revoke?'));
    await waitFor(() => expect(requests.some((r) => r.key === 'DELETE /api/devices/w')).toBe(true));
    expect(requests.find((r) => r.key === 'PUT /api/devices/w')!.body).toEqual({ name: 'Wall', dashboards: [{ id: 'home', operate: false }] });
  });

  it('explains a server without logins', async () => {
    answers['GET /api/devices'] = () => [404, {}];
    render(<DevicesDialog onClose={() => undefined} />);
    expect(await screen.findByText(/No login set up/)).toBeInTheDocument();
  });
});
