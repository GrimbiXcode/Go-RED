import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({
  fetchProject: vi.fn(),
  switchBranch: vi.fn(),
  createBranch: vi.fn(),
  deleteBranch: vi.fn(),
  mergeProject: vi.fn(),
  setRemote: vi.fn(),
  fetchRemote: vi.fn(),
  pushProject: vi.fn(),
  fetchSubflows: vi.fn(),
  fetchVersions: vi.fn(), fetchVersion: vi.fn(), saveVersion: vi.fn(), restoreVersion: vi.fn(), fetchFlows: vi.fn(), fetchFlow: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { ApiError } from '../utils/api';
import { ProjectDialog } from '../components/project/ProjectDialog';
import { ProjectStatusButton } from '../components/project/ProjectStatusButton';
import { useFlowStore } from '../store/flowStore';
import { useNotificationStore } from '../store/notificationStore';
import { useProjectStore } from '../store/projectStore';
import { useSubflowStore } from '../store/subflowStore';
import type { ProjectConflict, ProjectStatus } from '../types/generated';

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

const status = (over: Partial<ProjectStatus> = {}): ProjectStatus => ({ branch: 'main', head: 'h2', changes: 2, branches: [{ name: 'main', head: 'h2' }], ...over });

beforeEach(() => {
  vi.resetAllMocks();
  api.fetchProject.mockResolvedValue(status());
  api.fetchSubflows.mockResolvedValue([]);
  vi.spyOn(window, 'confirm').mockReturnValue(true);
  api.fetchVersions.mockResolvedValue(versions);
  api.fetchVersion.mockImplementation(async (id: string) => content[id]);
  api.saveVersion.mockReset().mockResolvedValue({});
  api.fetchFlows.mockResolvedValue([]);
  api.fetchFlow.mockRejectedValue(new ApiError('not found', 404));
  useNotificationStore.setState({ toasts: [] });
  useSubflowStore.setState({ subflows: [] });
  useFlowStore.setState({ flows: [], selectedFlowId: null, saveState: 'idle', flow: null, subflow: null, editVersion: 0, savedVersion: 0 });
  useProjectStore.setState({ status: null, versions: null, more: false, filter: { branch: null, file: null }, drafts: 0 });
});

describe('ProjectDialog', () => {
  it('compares the current state with the last version and saves a new one', async () => {
    render(<ProjectDialog onClose={vi.fn()} />);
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
    render(<ProjectDialog onClose={vi.fn()} />);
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
    render(<ProjectDialog onClose={vi.fn()} />);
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
    render(<ProjectDialog onClose={vi.fn()} />);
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
    render(<ProjectDialog onClose={vi.fn()} />);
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
      render(<ProjectDialog onClose={vi.fn()} />);
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(api.fetchVersion).not.toHaveBeenCalled();
      saved();
      await waitFor(() => expect(screen.getAllByTestId('version-item')).toHaveLength(2));
    } finally {
      useFlowStore.setState({ flushSave });
    }
  });

  it('saves only the checked changes', async () => {
    render(<ProjectDialog onClose={vi.fn()} />);
    fireEvent.click(await screen.findByLabelText('Save "Extra"'));
    fireEvent.click(screen.getByRole('button', { name: 'Save version' }));
    await waitFor(() => expect(api.saveVersion).toHaveBeenCalledWith('Main', ['flows/f.json']));
  });

  it('saves first when a switch would lose changes, and names what stops', async () => {
    useFlowStore.setState({ flows: [{ id: 'x', name: 'Heating', status: 'running' }] as never });
    api.fetchProject.mockResolvedValue(status({ branches: [{ name: 'main', head: 'h2' }, { name: 'test', head: 'h1' }] }));
    api.switchBranch.mockResolvedValue(status({ branch: 'test', head: 'h1', changes: 0 }));
    render(<ProjectDialog onClose={vi.fn()} />);
    fireEvent.click(await screen.findByTestId('project-branch'));
    fireEvent.click(screen.getByRole('button', { name: 'test' }));
    const prompt = await screen.findByTestId('project-leave');
    expect(within(prompt).getByTestId('project-stops')).toHaveTextContent('"Heating" is running and will be stopped');
    expect(api.switchBranch).not.toHaveBeenCalled();
    fireEvent.click(within(prompt).getByRole('button', { name: 'Save and continue' }));
    await waitFor(() => expect(api.switchBranch).toHaveBeenCalledWith('test'));
    expect(api.saveVersion).toHaveBeenCalledWith('Extra, Main');
  });

  it('settles the conflicts of a merged branch', async () => {
    const conflicts: ProjectConflict[] = [
      { key: 'code', kind: 'flow', id: 'f', name: 'Main', itemKind: 'node', itemId: 'a', itemName: 'Calc', nodeType: 'function', property: 'code', text: true, ours: 'same\none', theirs: 'same\ntwo' },
      { key: 'gone', kind: 'flow', id: 'f', name: 'Main', itemKind: 'node', itemId: 'b', itemName: 'Lamp', removed: 'theirs' },
      { key: 'name', kind: 'flow', id: 'f', name: 'Main', property: 'name', ours: 'A', theirs: '' },
    ];
    api.fetchProject.mockResolvedValue(status({ changes: 0, branches: [{ name: 'main', head: 'h2' }, { name: 'test', head: 'h1' }] }));
    api.mergeProject.mockImplementation(async ({ preview }) => ({ conflicts: preview ? conflicts : [], before: content.h1, after: content.h2, version: preview ? undefined : versions[0] }));
    render(<ProjectDialog onClose={vi.fn()} />);
    fireEvent.click(await screen.findByTestId('project-branch'));
    fireEvent.click(screen.getByRole('button', { name: 'Merge "test" into "main"' }));
    const cards = await screen.findAllByTestId('conflict');
    expect(cards.map((card) => within(card).getByRole('heading').textContent)).toEqual(['MainCalccode', 'MainLamp', 'MainName']);
    const done = screen.getByTestId('project-merge-done');
    expect(done).toBeDisabled();
    fireEvent.click(screen.getByRole('button', { name: 'All of "main"' }));
    expect(done).toBeEnabled();
    fireEvent.click(within(cards[1]).getByRole('radio', { name: /test.*Remove/ }));
    // Writing it anew starts from the chosen side.
    fireEvent.click(within(cards[0]).getByRole('radio', { name: /test/ }));
    fireEvent.click(within(cards[0]).getByRole('button', { name: 'Edit' }));
    expect(within(cards[0]).getByTestId('conflict-custom')).toHaveTextContent('two');
    fireEvent.click(done);
    await waitFor(() => expect(screen.queryByTestId('project-merge')).not.toBeInTheDocument());
    expect(api.mergeProject).toHaveBeenLastCalledWith(
      expect.objectContaining({ kind: 'merge', version: 'h1', head: 'h2', resolutions: { code: { use: 'custom', value: 'same\ntwo' }, gone: { use: 'theirs' }, name: { use: 'ours' } } })
    );
  });

  it('settles a text place by place', async () => {
    const conflicts: ProjectConflict[] = [
      {
        key: 'code', kind: 'flow', id: 'f', name: 'Main', itemKind: 'node', itemId: 'a', itemName: 'Calc', nodeType: 'function', property: 'code', text: true, ours: '-', theirs: '-',
        hunks: [{ text: 'start\n' }, { conflict: true, ours: 'one\n', theirs: 'two\n' }, { text: 'middle\n' }, { conflict: true, ours: 'end', theirs: 'last' }],
      },
    ];
    api.fetchProject.mockResolvedValue(status({ changes: 0, branches: [{ name: 'main', head: 'h2' }, { name: 'test', head: 'h1' }] }));
    api.mergeProject.mockImplementation(async ({ preview }) => ({ conflicts: preview ? conflicts : [], before: content.h1, after: content.h2, version: preview ? undefined : versions[0] }));
    render(<ProjectDialog onClose={vi.fn()} />);
    fireEvent.click(await screen.findByTestId('project-branch'));
    fireEvent.click(screen.getByRole('button', { name: 'Merge "test" into "main"' }));
    const places = within(await screen.findByTestId('conflict-hunks')).getAllByRole('radiogroup');
    expect(places).toHaveLength(2);
    const done = screen.getByTestId('project-merge-done');
    fireEvent.click(within(places[0]).getByRole('radio', { name: /test/ }));
    expect(done).toBeDisabled();
    fireEvent.click(within(places[1]).getByRole('radio', { name: 'Both' }));
    expect(done).toBeEnabled();
    fireEvent.click(done);
    await waitFor(() => expect(screen.queryByTestId('project-merge')).not.toBeInTheDocument());
    expect(api.mergeProject).toHaveBeenLastCalledWith(expect.objectContaining({ resolutions: { code: { use: 'custom', value: 'start\ntwo\nmiddle\nend\nlast' } } }));
  });

  it('connects a Git server and says in own words what is wrong', async () => {
    api.setRemote.mockRejectedValueOnce(new ApiError('login refused', 502, 'auth'));
    render(<ProjectDialog onClose={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Connect a Git server…' }));
    fireEvent.change(screen.getByLabelText('Address'), { target: { value: 'https://git/x.git' } });
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('The Git server refuses the login.');
    api.setRemote.mockResolvedValue(status({ remote: { url: 'https://git/x.git', hasToken: false, ahead: 2, behind: 1 } }));
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
    await waitFor(() => expect(screen.getByTestId('project-sync')).toHaveTextContent('Synchronize↑2↓1'));
  });

  it('offers what fits a version, also of another branch', async () => {
    api.fetchProject.mockResolvedValue(status({ changes: 0, branches: [{ name: 'main', head: 'h2' }, { name: 'test', head: 'h9' }] }));
    render(<ProjectDialog onClose={vi.fn()} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Actions for "second"' }));
    expect(screen.getByRole('menuitem', { name: 'Revert' })).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: 'Reset project to this state' })).not.toBeInTheDocument();
    fireEvent.keyDown(document, { key: 'Escape' });
    fireEvent.change(screen.getByLabelText('History'), { target: { value: 'test' } });
    await waitFor(() => expect(api.fetchVersions).toHaveBeenLastCalledWith({ head: 'h9', file: undefined }));
    fireEvent.click(screen.getByRole('button', { name: 'Actions for "first"' }));
    expect(screen.getByRole('menuitem', { name: 'Apply to "main"' })).toBeInTheDocument();
    expect(screen.queryByRole('menuitem', { name: 'Revert' })).not.toBeInTheDocument();
  });
});

describe('ProjectStatusButton', () => {
  it('shows branch and counts, or nothing without a project', async () => {
    api.fetchProject.mockResolvedValue(status({ changes: 3, remote: { url: 'u', hasToken: false, ahead: 0, behind: 2 } }));
    const { unmount } = render(<ProjectStatusButton />);
    expect(await screen.findByTestId('project-status')).toHaveTextContent(/^main●3↓2$/);
    unmount();
    api.fetchProject.mockRejectedValue(new ApiError('no versions', 404));
    useProjectStore.setState({ status: null });
    render(<ProjectStatusButton />);
    await waitFor(() => expect(api.fetchProject).toHaveBeenCalledTimes(2));
    expect(screen.queryByTestId('project-status')).not.toBeInTheDocument();
  });
});
