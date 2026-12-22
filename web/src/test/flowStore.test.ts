import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import type { Flow } from '../types/flow';
import type { Subflow } from '../types/generated';
import { useSubflowStore } from '../store/subflowStore';

vi.mock('../utils/api', () => ({
  fetchFlows: vi.fn(),
  fetchFlow: vi.fn(),
  createFlow: vi.fn(),
  updateFlow: vi.fn(),
  deleteFlow: vi.fn(),
  deployFlow: vi.fn(),
  deployAllFlows: vi.fn(),
  undeployFlow: vi.fn(),
  getNodes: vi.fn(),
  importFlow: vi.fn(),
  fetchSubflows: vi.fn(),
  fetchSubflow: vi.fn(),
  createSubflow: vi.fn(),
  updateSubflow: vi.fn(),
  deleteSubflow: vi.fn(),
}));

import * as api from '../utils/api';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import {
  useFlowStore,
  __resetFlowStoreForTests,
  AUTOSAVE_DELAY_MS,
  hasUndeployedChanges,
  isSummaryModified,
  selectModifiedOtherFlows,
  selectCanDeploy,
  selectCanUndo,
  selectCanRedo,
} from '../store/flowStore';

const T0 = '2026-01-01T00:00:00Z';

function makeFlow(overrides: Partial<Flow> = {}): Flow {
  return {
    id: 'f1',
    name: 'Flow',
    description: '',
    nodes: {},
    connections: [],
    status: 'draft',
    config: { maxConcurrency: 100, environment: {} },
    createdAt: T0,
    updatedAt: T0,
    ...overrides,
  };
}

async function openFlow(flow = makeFlow()) {
  vi.mocked(api.fetchFlow).mockResolvedValue(flow);
  await useFlowStore.getState().selectFlow(flow.id);
  return useFlowStore.getState();
}

const store = () => useFlowStore.getState();

beforeEach(() => {
  __resetFlowStoreForTests();
  vi.useFakeTimers();
  vi.mocked(api.updateFlow).mockReset();
  vi.mocked(api.updateFlow).mockImplementation(async (id, data) => ({
    ...makeFlow(),
    ...(data as Partial<Flow>),
    id,
    updatedAt: '2026-01-01T00:00:10Z',
  }));
  vi.mocked(api.deployAllFlows).mockReset();
  vi.mocked(api.deployAllFlows).mockImplementation(async (mode) => ({
    mode,
    results: [{ flowId: 'f2', status: 'running', updatedAt: '2026-01-01T00:00:10Z', deployedAt: '2026-01-01T00:00:20Z' }],
  }));
  vi.mocked(api.deployFlow).mockReset();
  vi.mocked(api.deployFlow).mockImplementation(async (id) => ({
    flowId: id,
    status: 'running',
    updatedAt: '2026-01-01T00:00:10Z',
    deployedAt: '2026-01-01T00:00:20Z',
  }));
});

afterEach(() => {
  vi.useRealTimers();
});

describe('flowStore document editing', () => {
  it('loads the selected flow with empty history', async () => {
    const state = await openFlow();
    expect(state.flow?.id).toBe('f1');
    expect(selectCanUndo(state)).toBe(false);
    expect(state.saveState).toBe('idle');
  });

  it('adds nodes, records history and autosaves once for a burst of edits', async () => {
    await openFlow();
    const a = store().addNode('inject', { x: 10, y: 10 });
    const b = store().addNode('debug', { x: 200, y: 10 });
    expect(a).toBeTruthy();
    expect(Object.keys(store().flow!.nodes)).toHaveLength(2);
    expect(store().saveState).toBe('pending');
    expect(api.updateFlow).not.toHaveBeenCalled();

    await vi.advanceTimersByTimeAsync(AUTOSAVE_DELAY_MS + 1);

    expect(api.updateFlow).toHaveBeenCalledTimes(1);
    const [, payload] = vi.mocked(api.updateFlow).mock.calls[0];
    expect(Object.keys(payload.nodes!)).toEqual([a, b]);
    expect(store().saveState).toBe('idle');
    expect(store().flow?.updatedAt).toBe('2026-01-01T00:00:10Z');
  });

  it('undo and redo walk the history and schedule saves', async () => {
    await openFlow();
    const a = store().addNode('inject', { x: 0, y: 0 })!;
    store().addNode('debug', { x: 100, y: 0 });
    expect(Object.keys(store().flow!.nodes)).toHaveLength(2);

    store().undo();
    expect(Object.keys(store().flow!.nodes)).toEqual([a]);
    expect(selectCanRedo(store())).toBe(true);

    store().undo();
    expect(Object.keys(store().flow!.nodes)).toHaveLength(0);
    expect(selectCanUndo(store())).toBe(false);

    store().redo();
    store().redo();
    expect(Object.keys(store().flow!.nodes)).toHaveLength(2);
    expect(selectCanRedo(store())).toBe(false);

    // A new edit after undo discards the redo branch.
    store().undo();
    store().addNode('function', { x: 50, y: 50 });
    expect(selectCanRedo(store())).toBe(false);
  });

  it('removing nodes also removes their connections', async () => {
    await openFlow();
    const a = store().addNode('inject', { x: 0, y: 0 })!;
    const b = store().addNode('debug', { x: 100, y: 0 })!;
    store().addConnection({ sourceNode: a, targetNode: b, sourcePort: 'output', targetPort: 'input' });
    expect(store().flow!.connections).toHaveLength(1);

    store().removeNodes([b]);
    expect(Object.keys(store().flow!.nodes)).toEqual([a]);
    expect(store().flow!.connections).toHaveLength(0);

    store().undo();
    expect(store().flow!.connections).toHaveLength(1);
  });

  it('ignores duplicate connections and connections to unknown nodes', async () => {
    await openFlow();
    const a = store().addNode('inject', { x: 0, y: 0 })!;
    const b = store().addNode('debug', { x: 100, y: 0 })!;
    const historyBefore = store().history.past.length;

    store().addConnection({ sourceNode: a, targetNode: b });
    store().addConnection({ sourceNode: a, targetNode: b, sourcePort: 'output', targetPort: 'input' });
    store().addConnection({ sourceNode: a, targetNode: 'ghost' });

    expect(store().flow!.connections).toHaveLength(1);
    expect(store().history.past.length).toBe(historyBefore + 1);
  });

  it('moveNodes records one history entry per drag and skips no-op moves', async () => {
    await openFlow();
    const a = store().addNode('inject', { x: 0, y: 0 })!;
    const before = store().history.past.length;

    store().moveNodes([{ id: a, position: { x: 0, y: 0 } }]);
    expect(store().history.past.length).toBe(before);

    store().moveNodes([{ id: a, position: { x: 40, y: 60 } }]);
    expect(store().flow!.nodes[a].position).toEqual({ x: 40, y: 60 });
    expect(store().history.past.length).toBe(before + 1);
  });

  it('updateNode changes name and config and is undoable', async () => {
    await openFlow();
    const a = store().addNode('function', { x: 0, y: 0 })!;
    store().updateNode(a, { name: 'Transform', config: { code: 'return msg;' } });
    expect(store().flow!.nodes[a].name).toBe('Transform');
    expect(store().flow!.nodes[a].config).toEqual({ code: 'return msg;' });

    store().updateNode(a, { name: 'Transform', config: { code: 'return msg;' } });
    store().undo();
    expect(store().flow!.nodes[a].name).toBe('');
  });
  it('updateNode can drop connections in the same undo step and keeps the description', async () => {
    await openFlow();
    const sw = store().addNode('switch', { x: 0, y: 0 })!;
    const a = store().addNode('debug', { x: 100, y: 0 })!;
    const b = store().addNode('debug', { x: 100, y: 100 })!;
    store().addConnection({ sourceNode: sw, targetNode: a, sourcePort: '0', targetPort: 'input' });
    store().addConnection({ sourceNode: sw, targetNode: b, sourcePort: '1', targetPort: 'input' });
    const stale = store().flow!.connections.find((c) => c.sourcePort === '1')!;

    store().updateNode(sw, { config: { rules: [{ operator: 'else' }] }, description: 'Only one rule now' }, { removeConnections: [stale.id] });
    expect(store().flow!.connections.map((c) => c.sourcePort)).toEqual(['0']);
    expect(store().flow!.nodes[sw].description).toBe('Only one rule now');

    store().undo();
    expect(store().flow!.connections).toHaveLength(2);
    expect(store().flow!.nodes[sw].description).toBeUndefined();

    // An empty description is not stored.
    store().redo();
    store().updateNode(sw, { description: '' });
    expect('description' in store().flow!.nodes[sw]).toBe(false);
  });
});

describe('flowStore save and deploy', () => {
  it('deploy flushes the pending save before deploying', async () => {
    await openFlow();
    store().addNode('debug', { x: 0, y: 0 });
    const calls: string[] = [];
    vi.mocked(api.updateFlow).mockImplementation(async (id, data) => {
      calls.push('save');
      return { ...makeFlow(), ...(data as Partial<Flow>), id, updatedAt: '2026-01-01T00:00:10Z' };
    });
    vi.mocked(api.deployFlow).mockImplementation(async (id) => {
      calls.push('deploy');
      return { flowId: id, status: 'running', updatedAt: '2026-01-01T00:00:10Z', deployedAt: '2026-01-01T00:00:20Z' };
    });

    await store().deploy();

    expect(calls).toEqual(['save', 'deploy']);
    expect(store().flow?.status).toBe('running');
    expect(store().flow?.deployedAt).toBe('2026-01-01T00:00:20Z');
    expect(hasUndeployedChanges(store())).toBe(false);
    expect(selectCanDeploy(store())).toBe(false);
  });

  it('reports undeployed changes after an edit and clears them on deploy', async () => {
    await openFlow(makeFlow({ status: 'running', updatedAt: T0, deployedAt: '2026-01-01T00:00:05Z' }));
    expect(hasUndeployedChanges(store())).toBe(false);

    store().addNode('debug', { x: 0, y: 0 });
    expect(hasUndeployedChanges(store())).toBe(true);
    expect(selectCanDeploy(store())).toBe(true);

    await store().deploy();
    expect(hasUndeployedChanges(store())).toBe(false);
  });

  it('a draft that never ran can always be deployed', async () => {
    await openFlow(makeFlow({ status: 'draft' }));
    expect(hasUndeployedChanges(store())).toBe(true);
    expect(selectCanDeploy(store())).toBe(true);
  });

  it('a failed save is surfaced, blocks deploy and is retried on the next flush', async () => {
    await openFlow();
    store().addNode('debug', { x: 0, y: 0 });
    vi.mocked(api.updateFlow).mockRejectedValueOnce(new Error('boom')).mockRejectedValueOnce(new Error('boom'));

    await vi.advanceTimersByTimeAsync(AUTOSAVE_DELAY_MS + 1);
    expect(store().saveState).toBe('error');
    expect(store().saveError).toBe('boom');

    // Deploy retries the save first; while that keeps failing it refuses to deploy.
    await expect(store().deploy()).rejects.toThrow('boom');
    expect(api.deployFlow).not.toHaveBeenCalled();
    expect(api.updateFlow).toHaveBeenCalledTimes(2);

    // Once the server accepts the save, the store recovers.
    await store().flushSave();
    expect(store().saveState).toBe('idle');
    expect(api.updateFlow).toHaveBeenCalledTimes(3);
  });

  it('saves once when several callers flush at the same time', async () => {
    await openFlow();
    store().addNode('debug', { x: 0, y: 0 });
    await Promise.all([store().flushSave(), store().flushSave()]);
    expect(api.updateFlow).toHaveBeenCalledTimes(1);
    expect(store().saveState).toBe('idle');
  });

  it('switching flows flushes the previous flow first', async () => {
    await openFlow();
    store().addNode('debug', { x: 0, y: 0 });
    vi.mocked(api.fetchFlow).mockResolvedValue(makeFlow({ id: 'f2', name: 'Other' }));

    await store().selectFlow('f2');

    expect(api.updateFlow).toHaveBeenCalledTimes(1);
    expect(vi.mocked(api.updateFlow).mock.calls[0][0]).toBe('f1');
    expect(store().flow?.id).toBe('f2');
    expect(selectCanUndo(store())).toBe(false);
  });

  it('server events update status and drop deleted flows', async () => {
    await openFlow();
    store().applyFlowList([{ id: 'f1', name: 'Flow', status: 'draft', nodeCount: 0, createdAt: T0, updatedAt: T0 }]);
    store().applyFlowStatus({ flowId: 'f1', status: 'running', deployedAt: '2026-01-01T00:00:20Z' });
    expect(store().flow?.status).toBe('running');
    expect(store().flows[0].status).toBe('running');

    store().applyFlowDeleted('f1');
    expect(store().flow).toBeNull();
    expect(store().flows).toHaveLength(0);
  });
});

describe('flowStore flow settings', () => {
  it('saves what happens when too many messages wait', async () => {
    const before = (await openFlow()).editVersion;
    store().updateFlowConfig({ overflow: 'drop' });
    store().updateFlowConfig({ overflow: 'drop' });
    expect(store().editVersion).toBe(before + 1);
    await store().flushSave();
    expect(vi.mocked(api.updateFlow).mock.calls[0][1].config).toMatchObject({ maxConcurrency: 100, overflow: 'drop' });
  });
});

describe('flowStore flow list', () => {
  const running = (id: string, updatedAt: string, deployedAt?: string) => ({
    id,
    name: id,
    status: 'running' as const,
    nodeCount: 0,
    createdAt: T0,
    updatedAt,
    deployedAt,
  });

  it('a listed flow is modified only while running with a draft newer than its deploy', () => {
    expect(isSummaryModified(running('a', '2026-01-01T00:00:10Z', '2026-01-01T00:00:05Z'))).toBe(true);
    expect(isSummaryModified(running('a', '2026-01-01T00:00:05Z', '2026-01-01T00:00:05Z'))).toBe(false);
    expect(isSummaryModified(running('a', '2026-01-01T00:00:10Z'))).toBe(false);
    expect(isSummaryModified({ ...running('a', '2026-01-01T00:00:10Z', '2026-01-01T00:00:05Z'), status: 'draft' })).toBe(false);
  });

  it('deployAll deploys the open flow and the other modified running flows through the store', async () => {
    await openFlow();
    store().applyFlowList([
      { id: 'f1', name: 'Flow', status: 'draft', nodeCount: 0, createdAt: T0, updatedAt: T0 },
      running('f2', '2026-01-01T00:00:10Z', '2026-01-01T00:00:05Z'),
      running('f3', '2026-01-01T00:00:05Z', '2026-01-01T00:00:05Z'),
    ]);
    expect(selectModifiedOtherFlows(store()).map((f) => f.id)).toEqual(['f2']);

    const count = await store().deployAll();

    expect(count).toBe(2);
    expect(vi.mocked(api.deployFlow).mock.calls.map(([id]) => id)).toEqual(['f1']);
    expect(api.deployAllFlows).toHaveBeenCalledWith('flows');
    expect(store().flows.find((f) => f.id === 'f2')?.deployedAt).toBe('2026-01-01T00:00:20Z');
    expect(selectModifiedOtherFlows(store())).toEqual([]);
  });

  it('deploys modified nodes only when that mode is chosen, and remembers the choice', async () => {
    await openFlow();
    store().setDeployMode('nodes');
    expect(localStorage.getItem('go-red.deployMode')).toBe('nodes');
    await store().deploy();
    expect(api.deployFlow).toHaveBeenCalledWith('f1', 'nodes');

    store().applyFlowList([running('f2', '2026-01-01T00:00:10Z', '2026-01-01T00:00:05Z')]);
    await store().deployAll();
    expect(api.deployAllFlows).toHaveBeenCalledWith('nodes');
    store().setDeployMode('full');
  });

  it('restartAll restarts every running flow in full', async () => {
    await openFlow();
    vi.mocked(api.deployAllFlows).mockResolvedValue({
      mode: 'full',
      results: [
        { flowId: 'f2', status: 'running', deployedAt: '2026-01-01T00:00:30Z' },
        { flowId: 'f3', status: 'error', message: 'failed to initialize node n' },
      ],
    });
    store().applyFlowList([running('f2', T0, T0), running('f3', T0, T0)]);
    expect(await store().restartAll()).toBe(1);
    expect(api.deployAllFlows).toHaveBeenCalledWith('full');
    expect(store().flows.find((f) => f.id === 'f3')?.status).toBe('error');
  });

  it('importFlow imports through the API and refreshes the flow list', async () => {
    const result = { format: 'go-red' as const, flowId: 'imp', name: 'Imported', flows: [], subflows: [], warnings: [], message: '' };
    vi.mocked(api.importFlow).mockResolvedValue(result);
    vi.mocked(api.fetchFlows).mockResolvedValue([{ id: 'imp', name: 'Imported', status: 'draft', nodeCount: 0, createdAt: T0, updatedAt: T0 }]);
    const file = new File(['{}'], 'flow.json');

    await expect(store().importFlow(file)).resolves.toBe(result);
    expect(api.importFlow).toHaveBeenCalledWith(file);
    expect(store().flows.map((f) => f.id)).toEqual(['imp']);
  });
});

describe('nodeTypesStore', () => {
  it('loads the catalogue and keeps the error of a failed load', async () => {
    useNodeTypesStore.setState({ nodeTypes: [], loading: false, error: null });
    vi.mocked(api.getNodes).mockResolvedValueOnce([{ type: 'inject' } as never]);
    await useNodeTypesStore.getState().loadNodeTypes();
    expect(useNodeTypesStore.getState().serverTypes.map((nt) => nt.type)).toEqual(['inject']);
    expect(useNodeTypesStore.getState().nodeTypes.map((nt) => nt.type)).toEqual(['inject', 'subflow-in', 'subflow-out']);

    vi.mocked(api.getNodes).mockRejectedValueOnce(new Error('offline'));
    await useNodeTypesStore.getState().loadNodeTypes();
    expect(useNodeTypesStore.getState()).toMatchObject({ loading: false, error: 'offline' });
  });
});

describe('subflows and groups in the flow store', () => {
  const subflow = (): Subflow => ({
    id: 'sf1',
    name: 'Double',
    nodes: { c: { id: 'c', type: 'change', name: '', position: { x: 200, y: 40 }, config: {}, disabled: false } },
    connections: [{ id: 'w1', sourceNode: '$in', sourcePort: '', targetNode: 'c', targetPort: 'input' }],
    inputs: [{ x: 20, y: 40 }],
    outputs: [],
    createdAt: T0,
    updatedAt: T0,
  });

  beforeEach(() => {
    vi.mocked(api.updateSubflow).mockReset();
    vi.mocked(api.updateSubflow).mockImplementation(async (id, body) => ({ ...(body as Subflow), id, updatedAt: '2026-01-01T00:00:10Z' }));
  });

  it('opens a subflow as a working copy, saves it to /api/subflows and never deploys it', async () => {
    vi.mocked(api.fetchSubflow).mockResolvedValue(subflow());
    await store().selectSubflow('sf1');
    expect(store().selectedFlowId).toBeNull();
    expect(store().subflow?.id).toBe('sf1');
    expect(Object.keys(store().flow!.nodes).sort()).toEqual(['$in', 'c']);
    expect(selectCanDeploy(store())).toBe(false);

    store().setSubflowPorts(true, 2);
    expect(Object.keys(store().flow!.nodes).sort()).toEqual(['$in', '$out:0', '$out:1', 'c']);
    store().updateSubflowMeta({ name: 'Triple' });
    await store().flushSave();

    expect(api.updateFlow).not.toHaveBeenCalled();
    const calls = vi.mocked(api.updateSubflow).mock.calls;
    const [id, body] = calls[calls.length - 1];
    expect(id).toBe('sf1');
    expect(body.name).toBe('Triple');
    expect(body.outputs).toHaveLength(2);
    expect(Object.keys(body.nodes)).toEqual(['c']);
    expect(body.connections[0]).toMatchObject({ sourceNode: '$in', targetNode: 'c' });
    expect(useSubflowStore.getState().subflows.map((s) => s.name)).toContain('Triple');

    // Removing the pseudo nodes by deleting them is not possible; the ports bar does it.
    store().removeNodes(['$in', 'c']);
    expect(Object.keys(store().flow!.nodes).sort()).toEqual(['$in', '$out:0', '$out:1']);
    await expect(store().deploy()).rejects.toThrow();
  });

  it('moves a selection into a new subflow and groups nodes undoably', async () => {
    await openFlow(
      makeFlow({
        nodes: {
          a: { id: 'a', type: 'inject', name: '', position: { x: 0, y: 0 }, config: {}, disabled: false },
          b: { id: 'b', type: 'change', name: '', position: { x: 200, y: 0 }, config: {}, disabled: false },
        },
        connections: [{ id: 'ab', sourceNode: 'a', sourcePort: 'output', targetNode: 'b', targetPort: 'input' }],
      })
    );
    vi.mocked(api.createSubflow).mockImplementation(async (body) => ({ ...subflow(), ...body, id: 'sf9' }) as Subflow);
    const created = await store().createSubflowFromSelection(['b'], 'Part');
    expect(created?.id).toBe('sf9');
    expect(vi.mocked(api.createSubflow).mock.calls[0][0]).toMatchObject({ name: 'Part', inputs: [{}] });
    const nodes = Object.values(store().flow!.nodes);
    expect(nodes.map((n) => n.type).sort()).toEqual(['inject', 'subflow:sf9']);
    expect(store().flow!.connections).toHaveLength(1);

    const groupId = store().groupSelection(['a'], 'Frame')!;
    expect(store().flow!.groups![groupId].nodes).toEqual(['a']);
    store().undo();
    expect(store().flow!.groups).toBeUndefined();
  });
});

describe('flowStore save conflicts', () => {
  const conflictError = Object.assign(new Error('the flow was changed meanwhile; reload it'), { status: 409 });

  it('sends the base revision, keeps the new one and stops saving after a conflict', async () => {
    await openFlow(makeFlow({ revision: 'r1' }));
    vi.mocked(api.updateFlow).mockImplementationOnce(async (id, data) => ({ ...makeFlow(), ...(data as Partial<Flow>), id, revision: 'r2' }));
    store().addNode('inject', { x: 0, y: 0 });
    await store().flushSave();
    expect(vi.mocked(api.updateFlow).mock.calls[0][1].baseRevision).toBe('r1');
    expect(store().flow?.revision).toBe('r2');

    vi.mocked(api.updateFlow).mockRejectedValueOnce(conflictError);
    store().addNode('debug', { x: 100, y: 0 });
    await store().flushSave();
    expect(store().saveError).toBe('The flow was changed elsewhere');
    expect(store().conflict).toBe(true);

    vi.mocked(api.updateFlow).mockClear();
    store().addNode('debug', { x: 200, y: 0 });
    await store().flushSave();
    expect(api.updateFlow).not.toHaveBeenCalled();
  });

  it('reload replaces the local document with the server version', async () => {
    await openFlow(makeFlow({ revision: 'r1' }));
    vi.mocked(api.updateFlow).mockRejectedValueOnce(conflictError);
    store().addNode('inject', { x: 0, y: 0 });
    await store().flushSave();

    vi.mocked(api.fetchFlow).mockResolvedValue(makeFlow({ revision: 'r9', name: 'Theirs' }));
    await store().resolveConflict('reload');
    expect(store().conflict).toBe(false);
    expect(store().flow?.name).toBe('Theirs');
    expect(Object.keys(store().flow!.nodes)).toHaveLength(0);
    expect(store().saveState).toBe('idle');
  });

  it('overwrite saves the local document on the server revision', async () => {
    await openFlow(makeFlow({ revision: 'r1' }));
    vi.mocked(api.updateFlow).mockRejectedValueOnce(conflictError);
    store().addNode('inject', { x: 0, y: 0 });
    await store().flushSave();

    vi.mocked(api.fetchFlow).mockResolvedValue(makeFlow({ revision: 'r9' }));
    vi.mocked(api.updateFlow).mockClear();
    await store().resolveConflict('overwrite');
    expect(store().conflict).toBe(false);
    const sent = vi.mocked(api.updateFlow).mock.calls[0][1];
    expect(sent.baseRevision).toBe('r9');
    expect(Object.keys(sent.nodes || {})).toHaveLength(1);
  });
});
