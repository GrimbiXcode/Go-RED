import { describe, it, expect, vi, beforeEach } from 'vitest';

const api = vi.hoisted(() => ({
  fetchProject: vi.fn(),
  fetchVersions: vi.fn(),
  fetchVersion: vi.fn(),
  saveVersion: vi.fn(),
  fetchRemote: vi.fn(),
  pushProject: vi.fn(),
  mergeProject: vi.fn(),
  switchBranch: vi.fn(),
  createBranch: vi.fn(),
  fetchFlows: vi.fn(),
  fetchFlow: vi.fn(),
  fetchSubflows: vi.fn(),
}));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { ApiError } from '../utils/api';
import { conflictPlace, conflictValue, stoppedFlows } from '../lib/project';
import { useFlowStore } from '../store/flowStore';
import { useProjectStore } from '../store/projectStore';
import type { ProjectConflict, ProjectStatus } from '../types/generated';

const refused = (code: string, status = 409) => new ApiError(code, status, code);
const flow = (id: string, name = id) => ({ id, name, status: 'draft', nodes: {}, connections: [], config: {}, createdAt: '', updatedAt: '', description: '' });
const content = (...flows: object[]) => ({ flows, subflows: [], dashboards: [], points: [] });
const conflict: ProjectConflict = { key: 'k', kind: 'flow', id: 'f', name: 'Main', itemKind: 'node', itemId: 'n', property: 'code', ours: 'a', theirs: 'b' };

/** The server: where the project stands, and what a fetch, push and merge do to it. */
let project: ProjectStatus;
const remote = (ahead: number, behind: number, head = 'r1') => ({ url: 'https://git/x', hasToken: true, head, ahead, behind });

beforeEach(() => {
  vi.resetAllMocks();
  project = { branch: 'main', head: 'h1', changes: 0, branches: [{ name: 'main', head: 'h1' }], remote: remote(0, 0) };
  api.fetchProject.mockImplementation(async () => project);
  api.fetchRemote.mockImplementation(async () => project);
  api.pushProject.mockImplementation(async () => (project = { ...project, remote: remote(0, 0, project.head) }));
  api.saveVersion.mockImplementation(async () => {
    project = { ...project, head: 'h2', changes: 0, remote: project.remote && { ...project.remote, ahead: project.remote.ahead + 1 } };
  });
  api.mergeProject.mockImplementation(async ({ preview }) => {
    const sides = { conflicts: [], before: content(flow('f')), after: content(flow('f')) };
    if (preview) return sides;
    project = { ...project, head: 'm1', remote: remote(project.remote!.ahead > 0 ? project.remote!.ahead + 1 : 0, 0) };
    return { ...sides, version: { hash: 'm1' } };
  });
  api.fetchVersions.mockResolvedValue([]);
  api.fetchVersion.mockImplementation(async (id: string) => (id === 'current' ? content(flow('f', 'Heating')) : content()));
  api.fetchFlows.mockResolvedValue([flow('f')]);
  api.fetchSubflows.mockResolvedValue([]);
  api.fetchFlow.mockImplementation(async (id: string) => flow(id));
  useFlowStore.setState({ flows: [], flow: null, subflow: null, selectedFlowId: null, saveState: 'idle', editVersion: 0, savedVersion: 0 });
  useProjectStore.setState({ status: null, versions: null, filter: { branch: null, file: null }, drafts: 0 });
});

const sync = (message = '', decide = vi.fn()) => useProjectStore.getState().sync(message, decide);

describe('sync', () => {
  it('has nothing to do when both are the same', async () => {
    const decide = vi.fn();
    expect(await sync('', decide)).toEqual({ got: 0, sent: 0 });
    expect(api.saveVersion).not.toHaveBeenCalled();
    expect(api.pushProject).not.toHaveBeenCalled();
    expect(decide).not.toHaveBeenCalled();
  });

  it('saves a version, merges what the server has and pushes, without a question', async () => {
    project = { ...project, changes: 1, remote: remote(0, 2) };
    const decide = vi.fn();
    expect(await sync('', decide)).toEqual({ got: 2, sent: 1 });
    expect(api.saveVersion).toHaveBeenCalledWith('Heating'); // the names of what changed
    expect(api.mergeProject.mock.calls.map(([request]) => [request.kind, request.version, request.head, request.preview])).toEqual([
      ['merge', 'r1', 'h2', true],
      ['merge', 'r1', 'h2', undefined],
    ]);
    expect(api.pushProject).toHaveBeenCalledTimes(1);
    expect(decide).not.toHaveBeenCalled();
    expect(useProjectStore.getState().drafts).toBe(1);
  });

  it('only merges when there is nothing to send, and saves with the typed message', async () => {
    project = { ...project, remote: remote(0, 3) };
    expect(await sync()).toEqual({ got: 3, sent: 0 });
    expect(api.pushProject).not.toHaveBeenCalled();
    project = { ...project, changes: 2 };
    expect(await sync('Warmer')).toEqual({ got: 0, sent: 1 });
    expect(api.saveVersion).toHaveBeenLastCalledWith('Warmer');
  });

  it('works for the first time: into an empty repository, and from one into an empty project', async () => {
    project = { ...project, remote: remote(4, 0, '') };
    expect(await sync()).toEqual({ got: 0, sent: 4 });
    project = { ...project, head: '', remote: remote(0, 5) };
    expect(await sync()).toEqual({ got: 5, sent: 0 });
    project = { ...project, head: '', remote: remote(0, 0, '') };
    expect(await sync()).toEqual({ got: 0, sent: 0 });
    expect(api.pushProject).toHaveBeenCalledTimes(1);
  });

  it('starts again once when somebody else was faster', async () => {
    project = { ...project, remote: remote(1, 0) };
    api.pushProject.mockImplementationOnce(async () => {
      project = { ...project, remote: remote(1, 1) };
      throw refused('rejected');
    });
    expect(await sync()).toEqual({ got: 1, sent: 1 });
    expect(api.pushProject).toHaveBeenCalledTimes(2);

    project = { ...project, remote: remote(1, 0) };
    api.pushProject.mockReset().mockRejectedValue(refused('rejected'));
    await expect(sync()).rejects.toMatchObject({ code: 'rejected' });
    expect(api.pushProject).toHaveBeenCalledTimes(2);
  });

  it('asks about conflicts and goes on with the answer', async () => {
    project = { ...project, remote: remote(1, 1) };
    const merged = api.mergeProject.getMockImplementation()!;
    api.mergeProject.mockImplementation(async (request) => (request.resolutions?.k ? merged(request) : { conflicts: [conflict], before: content(), after: content() }));
    const decide = vi.fn().mockResolvedValue({ k: { use: 'theirs' } });
    expect(await sync('', decide)).toEqual({ got: 1, sent: 1 });
    expect(decide).toHaveBeenCalledTimes(1);
    expect(decide.mock.calls[0][0].result.conflicts).toEqual([conflict]);
    expect(api.mergeProject).toHaveBeenLastCalledWith(expect.objectContaining({ resolutions: { k: { use: 'theirs' } }, head: 'h1' }));
  });

  it('merges and sends nothing when the question is called off', async () => {
    project = { ...project, remote: remote(1, 1) };
    api.mergeProject.mockResolvedValue({ conflicts: [conflict], before: content(), after: content() });
    expect(await sync('', vi.fn().mockResolvedValue(null))).toBeNull();
    expect(api.mergeProject.mock.calls.every(([request]) => request.preview)).toBe(true);
    expect(api.pushProject).not.toHaveBeenCalled();
    expect(useProjectStore.getState().drafts).toBe(0);
  });

  it('asks before a flow that runs goes away', async () => {
    useFlowStore.setState({ flows: [{ ...flow('gone', 'Heating'), status: 'running' }] as never });
    project = { ...project, remote: remote(0, 1) };
    const decide = vi.fn().mockResolvedValue({});
    expect(await sync('', decide)).toEqual({ got: 1, sent: 0 });
    expect(decide).toHaveBeenCalledTimes(1);
  });

  it('stops before anything when the edits cannot be saved', async () => {
    useFlowStore.setState({ saveState: 'error', saveError: 'disk full' });
    await expect(sync()).rejects.toThrow('disk full');
    expect(api.fetchRemote).not.toHaveBeenCalled();
  });
});

describe('merge', () => {
  const request = { kind: 'revert' as const, version: 'v', name: 'old', message: 'Reverted' };

  it('always shows what it does first; no changes nothing', async () => {
    expect(await useProjectStore.getState().merge(request, vi.fn().mockResolvedValue(null))).toBeNull();
    expect(api.mergeProject).toHaveBeenCalledTimes(1);
    const result = await useProjectStore.getState().merge(request, vi.fn().mockResolvedValue({}));
    expect(result?.version?.hash).toBe('m1');
  });

  it('looks again when the head moved, with the decisions made so far, and shows a refused decision', async () => {
    const merged = api.mergeProject.getMockImplementation()!;
    const failures = [refused('moved'), new ApiError('not a number', 400)];
    api.mergeProject.mockImplementation(async (body) => {
      if (body.preview) return { conflicts: [conflict], before: content(), after: content() };
      const failure = failures.shift();
      if (failure) {
        project = { ...project, head: 'h9' };
        throw failure;
      }
      return merged(body);
    });
    const decide = vi.fn().mockResolvedValue({ k: { use: 'ours' } });
    await useProjectStore.getState().merge(request, decide);
    expect(decide.mock.calls.map(([offer]) => [offer.resolutions, offer.error])).toEqual([
      [{}, undefined],
      [{ k: { use: 'ours' } }, undefined],
      [{ k: { use: 'ours' } }, 'not a number'],
    ]);
    expect(api.mergeProject).toHaveBeenLastCalledWith(expect.objectContaining({ head: 'h9' }));
  });

  it('says when there is nothing to do', async () => {
    api.mergeProject.mockResolvedValue({ upToDate: true, conflicts: [], before: content(), after: content() });
    const decide = vi.fn();
    expect((await useProjectStore.getState().merge(request, decide))?.upToDate).toBe(true);
    expect(decide).not.toHaveBeenCalled();
  });
});

describe('branches', () => {
  it('reloads the open flow after a switch, and reports drafts that were replaced', async () => {
    useFlowStore.setState({ flow: flow('f', 'Old') as never, selectedFlowId: 'f', flows: [flow('f')] as never });
    api.switchBranch.mockImplementation(async () => (project = { ...project, branch: 'b' }));
    api.fetchFlow.mockResolvedValue(flow('f', 'New'));
    await useProjectStore.getState().switchBranch('b');
    expect(useFlowStore.getState().flow?.name).toBe('New');
    expect(useProjectStore.getState()).toMatchObject({ drafts: 1, status: { branch: 'b' } });
  });

  it('keeps the drafts when a branch starts here', async () => {
    useProjectStore.setState({ status: project });
    api.createBranch.mockResolvedValue({ ...project, branch: 'b' });
    await useProjectStore.getState().createBranch('b');
    expect(useProjectStore.getState().drafts).toBe(0);
    await useProjectStore.getState().createBranch('c', 'older');
    expect(useProjectStore.getState().drafts).toBe(1);
  });

  it('is gone on a server without versions, and stays on any other failure', async () => {
    useProjectStore.setState({ status: project });
    api.fetchProject.mockRejectedValueOnce(new ApiError('down', 500));
    await useProjectStore.getState().refresh();
    expect(useProjectStore.getState().status).not.toBeNull();
    api.fetchProject.mockRejectedValueOnce(new ApiError('none', 404));
    await useProjectStore.getState().refresh();
    expect(useProjectStore.getState().status).toBeNull();
  });
});

describe('conflictPlace', () => {
  it('names flow, node and setting as the editor does', () => {
    const types = [{ type: 'switch', name: 'Switch', configSchema: { properties: { rules: { label: 'Rules' }, all: { label: 'Mode', options: [{ value: 'first', label: 'First match' }] } } } }] as never;
    const at = (over: Partial<ProjectConflict>) => ({ ...conflict, nodeType: 'switch', ...over });
    expect(conflictPlace(at({ property: 'rules/0/value' }), types)).toEqual(['Main', 'Switch', 'Rules', '1', 'value']);
    expect(conflictPlace(at({ kind: 'points', itemKind: 'point', itemName: 'Room', nodeType: '', property: 'unit' }), types)).toEqual(['Data points', 'Room', 'Unit']);
    expect(conflictPlace(at({ itemKind: '', itemId: '', nodeType: '', property: 'order' }), types)).toEqual(['Main', 'Order']);
    expect(conflictValue('first', at({ property: 'all' }), types)).toBe('First match');
    expect(conflictValue(true, at({ property: 'x' }), types)).toBe('yes');
  });

  it('counts a kept or removed flow for what stops', () => {
    const running = [{ id: 'f', name: 'Main', status: 'running' }] as never;
    const gone: ProjectConflict = { key: 'k', kind: 'flow', id: 'f', name: 'Main', removed: 'theirs' };
    const kept = content(flow('f')) as never;
    expect(stoppedFlows(running, kept, [gone])).toEqual([]);
    expect(stoppedFlows(running, kept, [gone], { k: { use: 'theirs' } })).toEqual(['Main']);
    expect(stoppedFlows(running, content() as never, [gone], { k: { use: 'ours' } })).toEqual([]);
  });
});
