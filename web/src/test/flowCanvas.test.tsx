import { describe, it, expect } from 'vitest';
import { flowNodeToCanvasNode, connectionToEdge, mergeCanvasNodes, lostPorts } from '../components/FlowCanvas';
import { freePosition } from '../lib/layout';
import type { InternalNode } from '@xyflow/react';
import { portLayoutKey } from '../components/NodeHandles';
import type { CanvasNode } from '../components/canvasTypes';
import type { FlowNode, NodeRegistry } from '../types/flow';

const registry: NodeRegistry = {
  inject: {
    id: 'inject',
    type: 'inject',
    name: 'Inject',
    description: '',
    category: 'input',
    inputs: [],
    outputs: [],
    configSchema: { properties: {}, required: [] },
    icon: '',
    tags: [],
  },
};

function node(id: string, overrides: Partial<FlowNode> = {}): FlowNode {
  return { id, type: 'inject', position: { x: 1, y: 2 }, config: {}, disabled: false, ...overrides };
}

describe('flowNodeToCanvasNode', () => {
  it('uses the registered renderer for known node types and the default one otherwise', () => {
    expect(flowNodeToCanvasNode(node('a'), registry, 'f').type).toBe('inject');
    expect(flowNodeToCanvasNode(node('b', { type: 'switch' }), registry, 'f').type).toBe('default');
  });

  it('falls back to the type name as label and to the origin as position', () => {
    const converted = flowNodeToCanvasNode({ ...node('a'), position: undefined as unknown as { x: number; y: number } }, registry, 'f');
    expect(converted.position).toEqual({ x: 0, y: 0 });
    expect(converted.data.label).toBe('Inject');
    expect(flowNodeToCanvasNode(node('b', { name: 'Named' }), registry, 'f').data.label).toBe('Named');
    expect(converted.data.flowId).toBe('f');
  });
});

describe('a node of a type the server lacks', () => {
  const connections = [{ id: 'c', sourceNode: 'x', targetNode: 'a', sourcePort: '2', targetPort: 'input' }];

  it('is marked and gets an output for every port its connections use', () => {
    const { data } = flowNodeToCanvasNode(node('x', { type: 'ui_chart' }), registry, 'f', connections, true);
    expect(data.missing).toBe(true);
    expect(data.outputs.map((port) => port.id)).toEqual(['output', '1', '2']);
    expect(flowNodeToCanvasNode(node('y', { type: 'ui_chart' }), registry, 'f', connections, true).data.outputs.map((port) => port.id)).toEqual(['output']);
  });

  it('is not claimed while the types load, for known types or for subflow instances', () => {
    expect(flowNodeToCanvasNode(node('x', { type: 'ui_chart' }), registry, 'f', connections).data.missing).toBe(false);
    expect(flowNodeToCanvasNode(node('x'), registry, 'f', connections, true).data.missing).toBe(false);
    expect(flowNodeToCanvasNode(node('x', { type: 'subflow:s' }), registry, 'f', connections, true).data.missing).toBe(false);
  });
});

describe('connectionToEdge', () => {
  it('maps ports to handles', () => {
    expect(connectionToEdge({ id: 'c', sourceNode: 'a', targetNode: 'b', sourcePort: '1', targetPort: 'input' })).toEqual({
      id: 'c',
      source: 'a',
      target: 'b',
      sourceHandle: '1',
      targetHandle: 'input',
    });
  });
});

describe('mergeCanvasNodes', () => {
  const incoming = (): CanvasNode[] => [
    flowNodeToCanvasNode(node('a', { position: { x: 10, y: 10 } }), registry, 'f'),
    flowNodeToCanvasNode(node('b', { position: { x: 20, y: 20 } }), registry, 'f'),
  ];

  it('keeps the on-screen position of a node that is being dragged', () => {
    const current: CanvasNode[] = [{ ...incoming()[0], position: { x: 99, y: 99 }, dragging: true }];
    const merged = mergeCanvasNodes(current, incoming());
    expect(merged[0].position).toEqual({ x: 99, y: 99 });
    expect(merged[1].position).toEqual({ x: 20, y: 20 });
  });

  it('keeps the selection and takes the store position for idle nodes', () => {
    const current: CanvasNode[] = [{ ...incoming()[0], position: { x: 99, y: 99 }, selected: true, dragging: false }];
    const merged = mergeCanvasNodes(current, incoming());
    expect(merged[0].position).toEqual({ x: 10, y: 10 });
    expect(merged[0].selected).toBe(true);
  });

  it('keeps the measured size so xyflow does not hide the node again', () => {
    const current: CanvasNode[] = [{ ...incoming()[0], measured: { width: 140, height: 36 } }];
    const merged = mergeCanvasNodes(current, incoming());
    expect(merged[0].measured).toEqual({ width: 140, height: 36 });
    expect(merged[1].measured).toBeUndefined();
  });

  it('drops nodes that no longer exist', () => {
    const merged = mergeCanvasNodes(incoming(), incoming().slice(1));
    expect(merged.map((n) => n.id)).toEqual(['b']);
  });
});

describe('lostPorts', () => {
  it('finds measured nodes whose ports xyflow has forgotten', () => {
    const canvasNode = { id: 'a', position: { x: 0, y: 0 }, data: {}, measured: { width: 10, height: 10 } };
    const internal = (handleBounds?: object) => ({ internals: { handleBounds } }) as unknown as InternalNode;
    expect(lostPorts(canvasNode, internal())).toBe(true);
    expect(lostPorts(canvasNode, internal({ source: [], target: [] }))).toBe(false);
    expect(lostPorts({ ...canvasNode, measured: undefined }, internal())).toBe(false);
    expect(lostPorts(canvasNode, undefined)).toBe(false);
  });
});

describe('freePosition', () => {
  it('centers the first node and puts the next ones beside it, never on top', () => {
    const at = { x: 400, y: 300 };
    const taken: { x: number; y: number }[] = [];
    for (let i = 0; i < 12; i++) taken.push(freePosition(taken, at));
    expect(taken[0]).toEqual({ x: 340, y: 280 });
    expect(taken[1]).toEqual({ x: 520, y: 280 });
    for (const a of taken) for (const b of taken) if (a !== b) expect(Math.abs(a.x - b.x) >= 140 || Math.abs(a.y - b.y) >= 36).toBe(true);
  });
});

describe('portLayoutKey', () => {
  const port = (id: string) => ({ id, name: id, description: '', required: false });

  it('changes when a port is added, removed or reordered, not when a label changes', () => {
    const base = portLayoutKey([port('input')], [port('0'), port('1')]);
    expect(portLayoutKey([port('input')], [port('0'), port('1'), port('2')])).not.toBe(base);
    expect(portLayoutKey([port('input')], [port('0')])).not.toBe(base);
    expect(portLayoutKey([port('input')], [port('1'), port('0')])).not.toBe(base);
    expect(portLayoutKey([port('input')], [{ ...port('0'), name: 'renamed' }, port('1')])).toBe(base);
  });
});
