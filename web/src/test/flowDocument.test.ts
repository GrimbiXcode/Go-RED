import { describe, it, expect } from 'vitest';
import type { FlowNode } from '../types/flow';
import {
  type FlowDocument,
  addConnection,
  addNode,
  addNodes,
  createNode,
  insertNodeOnEdge,
  isSameConnection,
  moveNodes,
  nudgeNodes,
  removeConnections,
  removeNodes,
  spliceNodeIntoEdge,
  updateNode,
} from '../lib/flowDocument';

function node(id: string, x = 0, y = 0, type = 'function'): FlowNode {
  return { id, type, name: '', position: { x, y }, config: {}, disabled: false };
}

function makeDoc(): FlowDocument {
  return {
    nodes: { a: node('a', 0, 0, 'inject'), b: node('b', 200, 0), c: node('c', 400, 0, 'debug') },
    connections: [{ id: 'ab', sourceNode: 'a', sourcePort: 'output', targetNode: 'b', targetPort: 'input' }],
  };
}

function ids(prefix = 'id') {
  let n = 0;
  return () => `${prefix}${++n}`;
}

describe('flowDocument', () => {
  it('compares connections with default ports', () => {
    expect(isSameConnection({ sourceNode: 'a', targetNode: 'b' }, { sourceNode: 'a', sourcePort: 'output', targetNode: 'b', targetPort: 'input' })).toBe(true);
    expect(isSameConnection({ sourceNode: 'a', sourcePort: '1', targetNode: 'b' }, { sourceNode: 'a', sourcePort: '0', targetNode: 'b' })).toBe(false);
  });

  it('adds a node without touching the input and refuses a taken id', () => {
    const doc = makeDoc();
    const next = addNode(doc, createNode('d', 'debug', { x: 1, y: 2 }, 'Out'))!;
    expect(next.nodes.d).toEqual({ id: 'd', type: 'debug', name: 'Out', position: { x: 1, y: 2 }, config: {}, disabled: false });
    expect(doc.nodes.d).toBeUndefined();
    expect(next.connections).toBe(doc.connections);
    expect(addNode(doc, createNode('a', 'debug', { x: 0, y: 0 }))).toBeNull();
    // Without repeat an inject node means an interval, as before the repeat modes.
    expect(createNode('i', 'inject', { x: 0, y: 0 }).config).toEqual({ repeat: 'none' });
  });

  it('adds nodes with their ids and only new connections between known nodes', () => {
    const doc = makeDoc();
    const result = addNodes(
      doc,
      [node('a'), node('x'), node('y')],
      [
        { id: 'xy', sourceNode: 'x', targetNode: 'y' },
        { id: 'dup', sourceNode: 'a', targetNode: 'b' },
        { id: 'ghost', sourceNode: 'x', targetNode: 'zzz' },
      ]
    )!;
    expect(result.ids).toEqual(['x', 'y']);
    expect(result.doc.connections.map((c) => c.id)).toEqual(['ab', 'xy']);
    expect(addNodes(doc, [node('a')], [])).toBeNull();
  });

  it('removes nodes with their connections and ignores unknown ids', () => {
    const next = removeNodes(makeDoc(), ['b', 'zzz'])!;
    expect(Object.keys(next.nodes)).toEqual(['a', 'c']);
    expect(next.connections).toEqual([]);
    expect(removeNodes(makeDoc(), ['zzz'])).toBeNull();
    expect(removeNodes(makeDoc(), [])).toBeNull();
  });

  it('moves and nudges nodes, skipping no-op moves', () => {
    const doc = makeDoc();
    expect(moveNodes(doc, [{ id: 'a', position: { x: 0, y: 0 } }])).toBeNull();
    expect(moveNodes(doc, [{ id: 'zzz', position: { x: 5, y: 5 } }])).toBeNull();
    expect(moveNodes(doc, [{ id: 'a', position: { x: 5, y: 6 } }])!.nodes.a.position).toEqual({ x: 5, y: 6 });
    const nudged = nudgeNodes(doc, ['a', 'b', 'zzz'], 20, -10)!;
    expect(nudged.nodes.a.position).toEqual({ x: 20, y: -10 });
    expect(nudged.nodes.b.position).toEqual({ x: 220, y: -10 });
    expect(nudgeNodes(doc, ['a'], 0, 0)).toBeNull();
    expect(doc.nodes.a.position).toEqual({ x: 0, y: 0 });
  });

  it('updates a node, drops connections in the same step and never stores an empty description', () => {
    const doc = makeDoc();
    expect(updateNode(doc, 'a', { name: '' })).toBeNull();
    expect(updateNode(doc, 'zzz', { name: 'x' })).toBeNull();
    const renamed = updateNode(doc, 'a', { name: 'Start', description: 'Kicks off' })!;
    expect(renamed.nodes.a).toMatchObject({ name: 'Start', description: 'Kicks off' });
    const cleared = updateNode(renamed, 'a', { description: '' })!;
    expect('description' in cleared.nodes.a).toBe(false);
    const pruned = updateNode(doc, 'a', {}, { removeConnections: ['ab'] })!;
    expect(pruned.connections).toEqual([]);
    expect(updateNode(doc, 'a', { config: {} })).toBeNull();
  });

  it('stores the order of messages only when it is not the default', () => {
    const doc = { nodes: { a: { id: 'a', type: 'debug', name: '', position: { x: 0, y: 0 }, config: {}, disabled: false } }, connections: [] };
    const ordered = updateNode(doc, 'a', { processing: 'ordered' })!;
    expect(ordered.nodes.a.processing).toBe('ordered');
    expect(updateNode(ordered, 'a', { processing: 'ordered' })).toBeNull();
    expect(updateNode(ordered, 'a', { processing: '' })!.nodes.a).not.toHaveProperty('processing');
  });

  it('adds connections with default ports and refuses duplicates and unknown nodes', () => {
    const doc = makeDoc();
    const next = addConnection(doc, { sourceNode: 'b', targetNode: 'c' }, ids('w'))!;
    expect(next.connections[1]).toEqual({ id: 'w1', sourceNode: 'b', sourcePort: 'output', targetNode: 'c', targetPort: 'input' });
    expect(addConnection(doc, { sourceNode: 'a', targetNode: 'b' })).toBeNull();
    expect(addConnection(doc, { sourceNode: 'a', targetNode: 'zzz' })).toBeNull();
  });

  it('removes connections by id', () => {
    expect(removeConnections(makeDoc(), ['ab'])!.connections).toEqual([]);
    expect(removeConnections(makeDoc(), ['zzz'])).toBeNull();
  });

  it('inserts a new node on a connection, rewiring both ends', () => {
    const doc = makeDoc();
    const next = insertNodeOnEdge(doc, createNode('n', 'function', { x: 100, y: 0 }), 'ab', ids('w'))!;
    expect(next.nodes.n.type).toBe('function');
    expect(next.connections).toEqual([
      { id: 'w1', sourceNode: 'a', sourcePort: 'output', targetNode: 'n', targetPort: 'input' },
      { id: 'w2', sourceNode: 'n', sourcePort: 'output', targetNode: 'b', targetPort: 'input' },
    ]);
    expect(insertNodeOnEdge(doc, createNode('n', 'function', { x: 0, y: 0 }), 'zzz')).toBeNull();
  });

  it('splices only an unconnected node into a connection', () => {
    const doc = makeDoc();
    const next = spliceNodeIntoEdge(doc, 'c', 'ab', ids('w'))!;
    expect(next.nodes).toBe(doc.nodes);
    expect(next.connections.map((c) => [c.sourceNode, c.targetNode])).toEqual([
      ['a', 'c'],
      ['c', 'b'],
    ]);
    expect(spliceNodeIntoEdge(doc, 'a', 'ab')).toBeNull();
    expect(spliceNodeIntoEdge(next, 'c', 'w1')).toBeNull();
    expect(spliceNodeIntoEdge(doc, 'zzz', 'ab')).toBeNull();
  });
});
