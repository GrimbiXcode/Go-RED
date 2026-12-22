import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { NodeMetadata } from '../types/node';
import type { Flow, FlowNode } from '../types/flow';

const api = vi.hoisted(() => ({
  fetchPoints: vi.fn(),
  fetchPoint: vi.fn(),
  createPoint: vi.fn(),
  savePoint: vi.fn(),
  addTile: vi.fn(),
  deployFlow: vi.fn(),
  updateFlow: vi.fn(),
}));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { NodeEditTray } from '../components/NodeEditTray';
import { canShowOnDashboard, showOnDashboard } from '../store/editorActions';
import { __resetFlowStoreForTests, useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { useNotificationStore } from '../store/notificationStore';
import { ApiError } from '../utils/api';

const node = (id: string, patch: Partial<FlowNode> = {}): FlowNode => ({ id, type: 'function', name: id, position: { x: 0, y: 0 }, config: {}, disabled: false, ...patch });
const port = (id: string) => ({ id, name: '', description: '', required: false });
const type = (name: string, inputs: string[], outputs: string[]) =>
  ({ type: name, name, category: 'function', inputs: inputs.map(port), outputs: outputs.map(port), configSchema: { properties: {} } }) as unknown as NodeMetadata;

function openFlow(patch: Partial<Flow> = {}) {
  const at = '2026-01-01T00:00:00Z';
  const flow = {
    id: 'f1',
    name: 'My House',
    description: '',
    status: 'running',
    updatedAt: at,
    deployedAt: at,
    nodes: { temp: node('temp'), sink: node('sink', { type: 'debug' }) },
    connections: [{ id: 'w', sourceNode: 'temp', sourcePort: 'second', targetNode: 'sink', targetPort: 'input' }],
    config: { maxConcurrency: 0, environment: {} },
    ...patch,
  } as unknown as Flow;
  useFlowStore.setState({ flow, selectedFlowId: 'f1' });
}
const pointNode = () => Object.values(useFlowStore.getState().flow!.nodes).find((n) => n.type === 'point');
const toast = () => useNotificationStore.getState().toasts.slice(-1)[0];

beforeEach(() => {
  __resetFlowStoreForTests();
  useNotificationStore.setState({ toasts: [] });
  const types = [type('function', ['input'], ['output', 'second']), type('debug', ['input'], []), type('point', ['input'], [])];
  useNodeTypesStore.setState({ nodeTypes: types, serverTypes: types });
  Object.values(api).forEach((fn) => fn.mockReset().mockResolvedValue({}));
  api.fetchPoints.mockResolvedValue([]);
  api.updateFlow.mockImplementation(async () => useFlowStore.getState().flow);
  api.deployFlow.mockResolvedValue({ status: 'running' });
  openFlow();
});

describe('show on dashboard', () => {
  it('adds point, node, wire and tile, and deploys a clean running flow by nodes', async () => {
    api.fetchPoints.mockResolvedValue([{ path: 'my-house/temp' }]);
    expect(await showOnDashboard({ nodeId: 'temp' })).toBe('my-house/temp-2');
    expect(api.createPoint).toHaveBeenCalledWith({ path: 'my-house/temp-2', name: 'temp', kind: 'auto', limits: {} });
    expect(pointNode()?.config.path).toBe('my-house/temp-2');
    expect(useFlowStore.getState().flow!.connections).toContainEqual(expect.objectContaining({ sourceNode: 'temp', sourcePort: 'output', targetNode: pointNode()!.id }));
    expect(api.addTile).toHaveBeenCalledWith('home', { point: 'my-house/temp-2', section: 'My House' });
    expect(api.deployFlow).toHaveBeenCalledWith('f1', 'nodes');
    expect(toast()).toMatchObject({ type: 'success', links: [{ href: '/d/home' }] });
  });

  it('uses the output of the wire', async () => {
    await showOnDashboard({ connectionId: 'w' });
    expect(useFlowStore.getState().flow!.connections).toContainEqual(expect.objectContaining({ sourcePort: 'second', targetNode: pointNode()!.id }));
  });

  it('never deploys changes the user has not deployed', async () => {
    useFlowStore.getState().updateNode('sink', { name: 'changed' });
    await showOnDashboard({ nodeId: 'temp' });
    expect(pointNode()).toBeDefined();
    expect(api.deployFlow).not.toHaveBeenCalled();
    // The toast offers the deploy instead of asking for it.
    const [deploy, open] = toast().links;
    expect(open.href).toBe('/d/home');
    deploy.onClick?.();
    await waitFor(() => expect(api.deployFlow).toHaveBeenCalledTimes(1));
  });

  it('gives a second call the same point', async () => {
    await showOnDashboard({ nodeId: 'temp' });
    const nodes = Object.keys(useFlowStore.getState().flow!.nodes).length;
    expect(await showOnDashboard({ nodeId: 'temp' })).toBe('my-house/temp');
    expect(Object.keys(useFlowStore.getState().flow!.nodes)).toHaveLength(nodes);
    expect(api.createPoint).toHaveBeenCalledTimes(1);
  });

  it('takes the next path when somebody was faster, and changes nothing when it fails', async () => {
    api.createPoint.mockRejectedValueOnce(new ApiError('exists', 409));
    expect(await showOnDashboard({ nodeId: 'temp' })).toBe('my-house/temp-2');
    openFlow();
    api.createPoint.mockRejectedValueOnce(new ApiError('permission denied', 403));
    expect(await showOnDashboard({ nodeId: 'temp' })).toBeNull();
    expect(pointNode()).toBeUndefined();
    expect(toast()).toMatchObject({ type: 'error' });
  });

  it('gives a command node and the wire leaving it only a tile', async () => {
    const command = node('cmd', { type: 'command', config: { path: 'house/lamp' } });
    openFlow({ nodes: { cmd: command, sink: node('sink', { type: 'debug' }) }, connections: [{ id: 'w', sourceNode: 'cmd', sourcePort: 'output', targetNode: 'sink', targetPort: 'input' }] });
    expect(await showOnDashboard({ nodeId: 'cmd' })).toBe('house/lamp');
    expect(await showOnDashboard({ connectionId: 'w' })).toBe('house/lamp');
    expect(api.addTile).toHaveBeenCalledTimes(2);
    expect(api.addTile).toHaveBeenCalledWith('home', { point: 'house/lamp', section: 'My House' });
    expect(api.createPoint).not.toHaveBeenCalled();
    expect(pointNode()).toBeUndefined();
    expect(canShowOnDashboard(command)).toBe(true);
    expect(canShowOnDashboard(node('cmd', { type: 'command' }))).toBe(false);
    openFlow({ nodes: { cmd: node('cmd', { type: 'command' }) } });
    expect(await showOnDashboard({ nodeId: 'cmd' })).toBeNull();
    expect(api.addTile).toHaveBeenCalledTimes(2);
  });

  it('is only offered where there is a value', () => {
    expect(canShowOnDashboard(node('a'))).toBe(true);
    expect(canShowOnDashboard(node('a', { type: 'debug' }))).toBe(false);
    expect(canShowOnDashboard(node('a', { type: 'point' }))).toBe(false);
    expect(canShowOnDashboard(node('a', { type: 'point', config: { path: 'x' } }))).toBe(true);
  });
});

describe('the settings of a point in the node dialog', () => {
  const state = { path: 'a/b', name: 'b', kind: 'number', value: 4, active: true, source: { flowId: 'f2', flowName: 'Other', nodeId: 'n' }, level: 'normal', staleAfter: 0, defined: true, definition: { path: 'a/b', kind: 'auto', limits: { warnHigh: 5 } } };
  const open = (onSave = vi.fn()) => {
    render(<NodeEditTray node={node('p', { type: 'point', config: { path: 'a/b' } })} onClose={vi.fn()} onSave={onSave} />);
    return onSave;
  };

  it('are saved on Done, and only when changed', async () => {
    api.fetchPoint.mockResolvedValue(state);
    const onSave = open();
    expect(await screen.findByTestId('point-current')).toHaveTextContent('Current value: 4');
    expect(screen.getByText(/Also written by the flow “Other”/)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('Alarm from'), { target: { value: '9' } });
    fireEvent.click(screen.getByTestId('config-done'));
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1));
    expect(api.savePoint).toHaveBeenCalledWith({ path: 'a/b', kind: 'auto', limits: { warnHigh: 5, alarmHigh: 9 } });
  });

  it('keep the dialog open when the server refuses them', async () => {
    api.fetchPoint.mockRejectedValue(new ApiError('not found', 404));
    api.savePoint.mockRejectedValue(new ApiError('limits must rise', 400));
    const onSave = open();
    expect(await screen.findByTestId('point-current')).toHaveTextContent('New data point');
    fireEvent.change(screen.getByLabelText('Name', { selector: '#point-name' }), { target: { value: 'Boiler' } });
    fireEvent.click(screen.getByTestId('config-done'));
    expect(await screen.findByRole('alert')).toHaveTextContent('limits must rise');
    expect(onSave).not.toHaveBeenCalled();
  });

  it('are not touched when nothing changed', async () => {
    api.fetchPoint.mockResolvedValue(state);
    const onSave = open();
    await screen.findByTestId('point-current');
    fireEvent.click(screen.getByTestId('config-done'));
    await waitFor(() => expect(onSave).toHaveBeenCalled());
    expect(api.savePoint).not.toHaveBeenCalled();
  });
});
