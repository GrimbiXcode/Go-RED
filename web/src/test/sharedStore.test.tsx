import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { Flow, FlowNode } from '../types/flow';
import type { ConfigNode } from '../types/generated';
import type { NodeMetadata } from '../types/node';

const api = vi.hoisted(() => ({
  fetchFlow: vi.fn(),
  updateFlow: vi.fn(),
  moveConfigNode: vi.fn(),
  deployFlow: vi.fn(),
  deployAllFlows: vi.fn(),
  fetchConfigNodes: vi.fn(),
}));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import '../i18n';
import { ConfigNodesPanel } from '../components/ConfigNodesPanel';
import { EndpointLock } from '../components/EndpointLock';
import { NodeEditTray } from '../components/NodeEditTray';
import { SharedNodeTray } from '../components/SharedNodeTray';
import { widgetRegistry } from '../components/config/widgets';
import { useEditorStore } from '../store/editorStore';
import { __resetFlowStoreForTests, useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { useNotificationStore } from '../store/notificationStore';
import { OvertakenError, SHARED_FLOW_ID, selectSharedModified, useSharedStore } from '../store/sharedStore';
import { ApiError } from '../utils/api';
import type { Property } from '../types/generated';

const node = (id: string, patch: Partial<FlowNode> = {}): FlowNode => ({ id, type: 'mqtt-broker', name: id, position: { x: 0, y: 0 }, config: { url: 'old' }, disabled: false, ...patch });
const flowOf = (id: string, nodes: FlowNode[], patch: Partial<Flow> = {}): Flow =>
  ({ id, name: id, description: '', status: 'running', nodes: Object.fromEntries(nodes.map((n) => [n.id, n])), connections: [], config: { maxConcurrency: 0, environment: {} }, createdAt: '', updatedAt: '2026-01-01T00:00:00Z', deployedAt: '2026-01-01T00:00:00Z', revision: 'r1', ...patch }) as Flow;
const property = { type: 'string', description: '', enum: [], pattern: '', label: 'URL', default: '' };
const brokerType = { type: 'mqtt-broker', name: 'MQTT Broker', category: 'config', inputs: [], outputs: [], configSchema: { properties: { url: property } } } as unknown as NodeMetadata;
const toasts = () => useNotificationStore.getState().toasts.map((toast) => toast.message);

beforeEach(() => {
  vi.resetAllMocks();
  __resetFlowStoreForTests();
  useNotificationStore.setState({ toasts: [] });
  useEditorStore.getState().closeConfig();
  useNodeTypesStore.setState({ nodeTypes: [brokerType], serverTypes: [brokerType] });
  useSharedStore.setState({ flow: flowOf(SHARED_FLOW_ID, [node('b')]) });
  api.updateFlow.mockImplementation(async (_id: string, body: Partial<Flow>) => flowOf(SHARED_FLOW_ID, Object.values(body.nodes!), { revision: 'r2', updatedAt: '2026-01-02T00:00:00Z' }));
});

describe('sharedStore', () => {
  it('applies a change again to what somebody else saved first', async () => {
    api.updateFlow.mockRejectedValueOnce(new ApiError('changed', 409));
    api.fetchFlow.mockResolvedValue(flowOf(SHARED_FLOW_ID, [node('b'), node('theirs')], { revision: 'r9' }));
    await useSharedStore.getState().saveNode(node('b'), { config: { url: 'new' } });
    const [, body] = api.updateFlow.mock.calls[1];
    expect(body.baseRevision).toBe('r9');
    expect(Object.keys(body.nodes)).toEqual(['b', 'theirs']);
    expect(body.nodes.b.config).toEqual({ url: 'new' });
    expect(selectSharedModified(useSharedStore.getState())).toBe(true);
  });

  it('does not replace what somebody else changed in the same node', async () => {
    useSharedStore.setState({ flow: flowOf(SHARED_FLOW_ID, [node('b', { config: { url: 'theirs' } })]) });
    await expect(useSharedStore.getState().saveNode(node('b'), { config: { url: 'mine' } })).rejects.toBeInstanceOf(OvertakenError);
    expect(api.updateFlow).not.toHaveBeenCalled();
  });

  it('loads only when an event says something new', async () => {
    await useSharedStore.getState().sync('r1', '2026-01-01T00:00:00Z');
    expect(api.fetchFlow).not.toHaveBeenCalled();
    api.fetchFlow.mockResolvedValue(flowOf(SHARED_FLOW_ID, [], { revision: 'r3' }));
    await useSharedStore.getState().sync('r3');
    expect(useSharedStore.getState().flow?.revision).toBe('r3');
  });
});

describe('moving a config node', () => {
  it('saves the flow first and takes over both drafts, also in the undo history', async () => {
    const before = flowOf('f1', [node('own'), node('fn', { type: 'function' })]);
    const after = flowOf('f1', [node('fn', { type: 'function' })], { revision: 'r5' });
    useFlowStore.setState({ flow: before, base: before, selectedFlowId: 'f1' });
    useFlowStore.getState().updateNode('own', { name: 'Plant' });
    const order: string[] = [];
    api.updateFlow.mockImplementation(async (_id: string, body: Partial<Flow>) => (order.push('save'), { ...before, ...body, revision: 'r4' }));
    api.moveConfigNode.mockImplementation(async () => (order.push('move'), { flow: after, shared: flowOf(SHARED_FLOW_ID, [node('b'), node('own')]) }));
    api.fetchFlow.mockResolvedValue(after);

    await useFlowStore.getState().moveConfigNode('own', true);
    expect(order).toEqual(['save', 'move']);
    expect(api.moveConfigNode).toHaveBeenCalledWith('f1', 'own', true);
    expect(Object.keys(useFlowStore.getState().flow!.nodes)).toEqual(['fn']);
    expect(Object.keys(useSharedStore.getState().flow!.nodes)).toEqual(['b', 'own']);
    useFlowStore.getState().undo();
    expect(Object.keys(useFlowStore.getState().flow!.nodes)).toEqual(['fn']);
  });

  it('is offered for config nodes of a flow, not in subflows', () => {
    const onSave = vi.fn();
    const { unmount } = render(<NodeEditTray node={node('own')} scope="flow" onClose={vi.fn()} onSave={onSave} />);
    fireEvent.change(screen.getByLabelText('Belongs to'), { target: { value: 'shared' } });
    fireEvent.click(screen.getByTestId('config-done'));
    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ name: 'own' }), 'shared');
    unmount();
    render(<NodeEditTray node={node('own')} onClose={vi.fn()} onSave={onSave} />);
    expect(screen.queryByLabelText('Belongs to')).not.toBeInTheDocument();
  });
});

describe('deploying all', () => {
  it('takes changed shared config nodes along and reports when they fail', async () => {
    useSharedStore.setState({ flow: flowOf(SHARED_FLOW_ID, [node('b')], { updatedAt: '2026-01-02T00:00:00Z' }) });
    api.fetchFlow.mockResolvedValue(flowOf(SHARED_FLOW_ID, [node('b')]));
    api.deployAllFlows.mockResolvedValueOnce({ results: [{ flowId: SHARED_FLOW_ID, status: 'running' }] });
    expect(await useFlowStore.getState().deployAll()).toBe(0);
    await waitFor(() => expect(selectSharedModified(useSharedStore.getState())).toBe(false));

    useSharedStore.setState({ flow: flowOf(SHARED_FLOW_ID, [node('b')], { updatedAt: '2026-01-02T00:00:00Z' }) });
    api.deployAllFlows.mockResolvedValueOnce({ results: [{ flowId: SHARED_FLOW_ID, status: 'running', message: 'bad url' }] });
    await expect(useFlowStore.getState().deployAll()).rejects.toThrow('bad url');
  });
});

describe('SharedNodeTray', () => {
  it('stays open when somebody else was faster; saving again replaces their version', async () => {
    const onClose = vi.fn();
    render(<SharedNodeTray nodeId="b" onClose={onClose} />);
    fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'mine' } });
    act(() => useSharedStore.setState({ flow: flowOf(SHARED_FLOW_ID, [node('b', { config: { url: 'theirs' } })]) }));
    fireEvent.click(screen.getByTestId('config-done'));
    await waitFor(() => expect(toasts()[0]).toContain('Somebody else changed this node'));
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('config-done'));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(useSharedStore.getState().flow!.nodes.b.config).toEqual({ url: 'mine' });
  });

  it('cannot be moved to a flow when none is open', () => {
    render(<SharedNodeTray nodeId="b" onClose={vi.fn()} />);
    expect(screen.getByLabelText('Belongs to')).toBeDisabled();
  });
});

describe('ConfigNodesPanel with shared config nodes', () => {
  const entry: ConfigNode = {
    container: { kind: 'shared', id: SHARED_FLOW_ID, name: '' },
    nodeId: 'b',
    type: 'mqtt-broker',
    name: 'Plant',
    usedBy: ['x', 'y'],
    usedIn: [
      { container: { kind: 'flow', id: 'f1', name: 'Line 1' }, nodes: 1 },
      { container: { kind: 'subflow', id: 's1', name: 'Alarm' }, nodes: 1 },
    ],
    changed: true,
  };

  it('shows who uses them and asks before a used one is deleted', async () => {
    api.fetchConfigNodes.mockResolvedValue([entry]);
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true);
    render(<ConfigNodesPanel onOpen={vi.fn()} />);
    expect(await screen.findByText('2 nodes in 2 flows')).toHaveAttribute('title', 'Line 1, Subflow Alarm');
    expect(screen.getByText(/not deployed/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Delete Plant' }));
    await waitFor(() => expect(confirm).toHaveBeenCalledWith(expect.stringContaining('Line 1, Subflow Alarm')));
    expect(api.updateFlow).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Delete Plant' }));
    await waitFor(() => expect(useSharedStore.getState().flow!.nodes).toEqual({}));
  });

  it('adds one and opens its tray', async () => {
    api.fetchConfigNodes.mockResolvedValue([]);
    render(<ConfigNodesPanel onOpen={vi.fn()} />);
    fireEvent.change(screen.getByTestId('add-shared'), { target: { value: 'mqtt-broker' } });
    await waitFor(() => expect(useEditorStore.getState().sharedConfigId).not.toBeNull());
    expect(useSharedStore.getState().flow!.nodes[useEditorStore.getState().sharedConfigId!].type).toBe('mqtt-broker');
  });
});

describe('references to shared config nodes', () => {
  const select = (nodes: FlowNode[], shared = false) => {
    const NodeSelect = widgetRegistry.nodeSelect;
    const onChange = vi.fn();
    const context = { flow: flowOf('f1', nodes), nodeTypes: [brokerType], nodeId: 'in', shared };
    render(<NodeSelect id="broker" property={{ type: 'string', widget: 'nodeSelect', nodeTypes: ['mqtt-broker'] } as unknown as Property} value="" onChange={onChange} setInvalid={() => {}} context={context} />);
    return screen.getByTestId('node-select-broker');
  };
  const options = (element: HTMLElement) => Array.from(element.querySelectorAll('optgroup')).map((group) => [group.label, ...Array.from(group.querySelectorAll('option')).map((o) => o.value)]);

  it('are offered beside those of the flow, whose own node hides one with the same id', () => {
    useSharedStore.setState({ flow: flowOf(SHARED_FLOW_ID, [node('b'), node('own')]) });
    expect(options(select([node('own'), node('in', { type: 'mqtt in' })]))).toEqual([
      ['This flow', 'own'],
      ['All flows', 'b'],
    ]);
  });

  it('a shared config node only refers to shared ones', () => {
    const element = select([node('b')], true);
    expect(options(element)).toEqual([]);
    expect(Array.from(element.querySelectorAll('option')).map((o) => o.value)).toEqual(['', 'b']);
  });

  it('close the lock of an endpoint', () => {
    useSharedStore.setState({ flow: flowOf(SHARED_FLOW_ID, [node('p', { type: 'http-auth', name: 'Plant login', config: { method: 'jwt' } })]) });
    const endpoint = { configSchema: { properties: { auth: { type: 'string', nodeTypes: ['http-auth'] } } } } as unknown as NodeMetadata;
    render(<EndpointLock node={node('h', { config: { auth: 'p' } })} metadata={endpoint} />);
    expect(screen.getByTestId('endpoint-lock')).toHaveAccessibleName('Access with Plant login');
  });
});
