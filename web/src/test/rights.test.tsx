import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({
  fetchFlow: vi.fn(),
  fetchFlows: vi.fn(),
  updateFlow: vi.fn(),
  createFlow: vi.fn(),
  deployFlow: vi.fn(),
  deployAllFlows: vi.fn(),
  fetchUsers: vi.fn(),
  fetchDashboards: vi.fn(),
  createUser: vi.fn(),
  updateUser: vi.fn(),
  deleteUser: vi.fn(),
  setFlowArea: vi.fn(),
  changePassword: vi.fn(),
}));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { FlowTabs } from '../components/FlowTabs';
import { PasswordDialog } from '../components/PasswordDialog';
import { StatusBar } from '../components/StatusBar';
import { UsersDialog } from '../components/UsersDialog';
import { areaForNew, mayDeploy, mayDevelop, mayDevelopSome, mayPublish, useAccessStore } from '../lib/access';
import { useFlowStore, selectCanUndo, __resetFlowStoreForTests } from '../store/flowStore';
import { useNotificationStore } from '../store/notificationStore';
import { ApiError } from '../utils/api';
import type { Access, FlowRight, Rights } from '../types/generated';
import type { Flow } from '../types/flow';

const none: FlowRight = { all: false };
const every: FlowRight = { all: true };
const only = (...areas: string[]): FlowRight => ({ all: false, areas });
const login = (develop: FlowRight, deploy: FlowRight, patch: Partial<Access> = {}): Access => ({ editor: true, edit: false, develop, deploy, dashboards: [], ...patch });
const T0 = '2026-01-01T00:00:00Z';
const flow = (id: string, patch: Partial<Flow> = {}) =>
  ({ id, name: id, description: '', nodes: {}, connections: [], status: 'running', config: { maxConcurrency: 1, environment: {} }, createdAt: T0, updatedAt: T0, revision: 'r1', ...patch }) as Flow;

beforeEach(() => {
  __resetFlowStoreForTests();
  for (const mock of Object.values(api)) mock.mockReset();
  api.fetchDashboards.mockResolvedValue([{ id: 'home', name: '' }]);
  useNotificationStore.setState({ toasts: [] });
});
afterEach(() => {
  useAccessStore.setState({ access: null, areas: {} });
  vi.unstubAllGlobals();
});

describe('rights', () => {
  it('cover all flows or those of an area', () => {
    const areas = { a: 'hall', b: 'office' };
    const state = { access: login(only('hall'), every), areas };
    expect(['a', 'b', 'c', undefined].map((id) => mayDevelop(state, id))).toEqual([true, false, false, false]);
    expect(['a', 'b', 'c', undefined].map((id) => mayDeploy(state, id))).toEqual([true, true, true, true]);
    expect(mayDevelopSome(state)).toBe(true);
    expect(mayPublish(state)).toBe(false);
    expect(mayPublish({ access: login(every, every), areas })).toBe(true);
    expect(mayDevelopSome({ access: login(none, every), areas })).toBe(false);
    expect(mayDevelop({ access: null, areas })).toBe(true);
    expect(mayDevelop({ access: login(none, none, { edit: true }), areas })).toBe(true);
  });

  it('a new flow goes to an area of the login', () => {
    useAccessStore.setState({ access: login(only('hall', 'yard'), none), areas: { a: 'yard', b: 'office' } });
    expect([areaForNew('a'), areaForNew('b'), areaForNew(null)]).toEqual(['yard', 'hall', 'hall']);
    useAccessStore.setState({ access: login(every, none) });
    expect(areaForNew('a')).toBeUndefined();
  });
});

describe('a flow somebody may only look at', () => {
  beforeEach(async () => {
    useAccessStore.setState({ access: login(only('hall'), none), areas: { mine: 'hall' } });
    api.fetchFlow.mockImplementation(async (id: string) => flow(id));
    await useFlowStore.getState().selectFlow('other');
  });

  it('takes no changes and says why', () => {
    const store = useFlowStore.getState();
    expect(store.addNode('debug', { x: 0, y: 0 })).toBeNull();
    store.renameFlow('No');
    store.updateFlowConfig({ maxConcurrency: 7 });
    const { flow: open, editVersion, saveState } = useFlowStore.getState();
    expect([open?.name, open?.nodes, editVersion, saveState, selectCanUndo(useFlowStore.getState())]).toEqual(['other', {}, 0, 'idle', false]);
    expect(useNotificationStore.getState().toasts[0].message).toBe('You do not have the right to change this flow');
    render(<StatusBar flow={open} saveState="idle" saveError={null} />);
    expect(screen.getByTestId('read-only')).toHaveTextContent('View only');
    expect(screen.queryByTestId('save-state')).toBeNull();
  });

  it('a flow of their area can be changed', async () => {
    await useFlowStore.getState().selectFlow('mine');
    expect(useFlowStore.getState().addNode('debug', { x: 0, y: 0 })).not.toBeNull();
  });

  it('a new flow says its area and can be changed at once', async () => {
    api.createFlow.mockResolvedValue(flow('new'));
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, json: async () => ({ flows: { mine: 'hall', new: 'hall' } }) })));
    await useFlowStore.getState().createFlow('New');
    expect(api.createFlow).toHaveBeenCalledWith({ name: 'New', description: undefined, area: 'hall' });
    expect(mayDevelop(useAccessStore.getState(), 'new')).toBe(true);
  });

  it('has a tab without rename and delete', () => {
    const flows = [flow('mine'), flow('other')].map((f) => ({ ...f, nodeCount: 0 }));
    const props = { flows, selectedFlowId: 'other', onSelectFlow: vi.fn(), onCreateFlow: vi.fn(), onDeleteFlow: vi.fn(), onRenameFlow: vi.fn(), onDuplicateFlow: vi.fn() };
    const { rerender } = render(<FlowTabs {...props} />);
    fireEvent.contextMenu(screen.getByTestId('flow-tab-other'));
    expect(screen.getByRole('menuitem', { name: 'Rename' })).toBeDisabled();
    expect(screen.getByRole('menuitem', { name: 'Duplicate' })).toBeEnabled();
    fireEvent.doubleClick(screen.getByTestId('flow-tab-other'));
    expect(screen.queryByTestId('tab-rename-input')).toBeNull();
    fireEvent.contextMenu(screen.getByTestId('flow-tab-mine'));
    expect(screen.getByRole('menuitem', { name: 'Rename' })).toBeEnabled();
    expect(screen.getByTestId('flow-tab-mine')).toHaveAttribute('title', 'mine\nArea: hall');
    expect(screen.getByRole('button', { name: 'New flow' })).toBeInTheDocument();
    useAccessStore.setState({ access: login(none, every) });
    rerender(<FlowTabs {...props} />);
    expect(screen.queryByRole('button', { name: 'New flow' })).toBeNull();
  });
});

describe('deploying', () => {
  it('runs what is on the screen, not what somebody saved just before', async () => {
    api.fetchFlow.mockResolvedValueOnce(flow('a')).mockResolvedValue(flow('a', { revision: 'r2', description: 'theirs' }));
    await useFlowStore.getState().selectFlow('a');
    api.deployFlow.mockRejectedValue(new ApiError('flow was changed', 409));
    await expect(useFlowStore.getState().deploy()).rejects.toThrow('Somebody changed the flow');
    expect(api.deployFlow).toHaveBeenCalledWith('a', 'full', 'r1');
    expect(useFlowStore.getState().flow?.description).toBe('theirs');
    api.deployFlow.mockRejectedValue(new ApiError('something else', 409));
    await expect(useFlowStore.getState().deploy()).rejects.toThrow('something else');
  });

  it('of all flows leaves out those of others', async () => {
    useAccessStore.setState({ access: login(every, only('hall')), areas: {} });
    const changed = { ...flow('b', { deployedAt: T0, updatedAt: '2026-01-02T00:00:00Z' }), nodeCount: 0 };
    useFlowStore.setState({ flows: [changed] });
    expect(await useFlowStore.getState().deployAll()).toBe(0);
    expect(api.deployAllFlows).not.toHaveBeenCalled();
  });
});

describe('UsersDialog', () => {
  const rights = (patch: Partial<Rights>): Rights => ({ admin: false, read: false, develop: none, deploy: none, dashboards: [], ...patch });
  const users = {
    editable: true,
    minPassword: 12,
    users: [
      { username: 'anna', rights: rights({ admin: true, read: true, develop: every, deploy: every }) },
      { username: 'ben', rights: rights({ read: true, develop: only('hall'), dashboards: [{ id: 'home', operate: true }] }) },
    ],
  };
  beforeEach(() => {
    api.fetchUsers.mockResolvedValue(users);
    useAccessStore.setState({ areas: { a: 'hall', b: 'office' } });
  });
  const form = () => within(screen.getByTestId('user-form'));

  it('creates a user with rights for areas', async () => {
    api.createUser.mockRejectedValueOnce(new ApiError('there is one', 409, 'taken')).mockResolvedValue({});
    render(<UsersDialog onClose={() => undefined} />);
    const [anna, ben] = await screen.findAllByTestId('user-entry');
    expect(anna).toHaveTextContent('Administrator');
    expect(ben).toHaveTextContent('Edit: hall · Start dashboard: View and operate');

    fireEvent.click(screen.getByRole('button', { name: 'Add a user' }));
    const create = form().getByRole('button', { name: 'Create' });
    fireEvent.change(form().getByLabelText('User name'), { target: { value: 'cleo' } });
    fireEvent.change(form().getByLabelText(/^Password/), { target: { value: 'too short' } });
    expect(create).toBeDisabled();
    fireEvent.change(form().getByLabelText(/^Password/), { target: { value: 'long enough for it' } });
    expect(create).toBeEnabled();
    fireEvent.change(form().getByLabelText(/^Deploy flows/), { target: { value: 'areas' } });
    expect(create).toBeDisabled();
    const areas = form().getByLabelText('Areas: Deploy flows');
    fireEvent.change(areas, { target: { value: 'büro' } });
    expect(create).toBeDisabled();
    fireEvent.change(areas, { target: { value: 'yard' } });
    fireEvent.click(form().getByRole('button', { name: '+ office' }));
    fireEvent.click(create);
    expect(await screen.findByRole('alert')).toHaveTextContent('There is a user or a device with this name.');
    fireEvent.click(create);
    await waitFor(() => expect(screen.queryByTestId('user-form')).toBeNull());
    expect(api.createUser).toHaveBeenLastCalledWith({
      username: 'cleo',
      password: 'long enough for it',
      rights: rights({ read: true, develop: every, deploy: only('yard', 'office') }),
    });
  });

  it('changes and deletes one', async () => {
    api.updateUser.mockResolvedValue({});
    api.deleteUser.mockRejectedValue(new ApiError('x', 409, 'lastAdmin'));
    render(<UsersDialog onClose={() => undefined} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Change ben' }));
    fireEvent.click(form().getByLabelText(/^Dashboards only/));
    fireEvent.click(form().getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(api.updateUser).toHaveBeenCalledWith('ben', { rights: rights({ dashboards: [{ id: 'home', operate: true }] }) }));
    fireEvent.click(await screen.findByRole('button', { name: 'Delete anna' }));
    expect(api.deleteUser).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Really delete?' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('One user has to stay an administrator.');
  });

  it('only shows users of the configuration file', async () => {
    api.fetchUsers.mockResolvedValue({ ...users, editable: false });
    render(<UsersDialog onClose={() => undefined} />);
    expect(await screen.findByText(/in the configuration file/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Add a user' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Change ben' })).toBeNull();
  });

  it('moves flows between areas', async () => {
    api.setFlowArea.mockResolvedValue({ flows: { a: 'yard', b: 'office' } });
    useFlowStore.setState({ flows: [{ ...flow('a'), nodeCount: 0 }] });
    render(<UsersDialog onClose={() => undefined} />);
    fireEvent.click(screen.getByRole('tab', { name: 'Areas' }));
    const field = await screen.findByLabelText('Area of a');
    expect(field).toHaveValue('hall');
    fireEvent.change(field, { target: { value: 'not good' } });
    fireEvent.blur(field);
    expect(await screen.findByText(/^Letters without accents/)).toBeInTheDocument();
    expect(api.setFlowArea).not.toHaveBeenCalled();
    fireEvent.change(field, { target: { value: 'yard' } });
    fireEvent.keyDown(field, { key: 'Enter' });
    await waitFor(() => expect(useAccessStore.getState().areas.a).toBe('yard'));
    expect(api.setFlowArea).toHaveBeenCalledWith('a', 'yard');
  });
});

it('changes the own password', async () => {
  const onClose = vi.fn();
  useAccessStore.setState({ access: login(none, none, { minPassword: 12 }) });
  api.changePassword.mockRejectedValueOnce(new ApiError('x', 422, 'oldPassword')).mockResolvedValue(undefined);
  render(<PasswordDialog onClose={onClose} />);
  const type = (label: RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
  type(/^Current password/, 'old');
  type(/^New password/, 'long enough for it');
  type(/^Repeat/, 'long enough for');
  expect(screen.getByRole('alert')).toHaveTextContent('The passwords differ.');
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled();
  type(/^Repeat/, 'long enough for it');
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('The current password is wrong.'));
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  await waitFor(() => expect(onClose).toHaveBeenCalled());
});
