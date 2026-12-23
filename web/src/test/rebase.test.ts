import { describe, expect, it } from 'vitest';
import type { FlowDocument } from '../lib/flowDocument';
import { rebaseDocument } from '../lib/rebase';

const node = (id: string, x = 0, config: Record<string, unknown> = {}) => ({ id, type: 'debug', name: '', position: { x, y: 0 }, config, disabled: false });
const nodes = (...list: ReturnType<typeof node>[]) => Object.fromEntries(list.map((n) => [n.id, n]));
const wire = (from: string, to: string) => ({ id: `${from}${to}`, sourceNode: from, sourcePort: 'output', targetNode: to, targetPort: 'input' });
const group = (id: string, ...members: string[]) => ({ id, nodes: members, x: 0, y: 0, w: 1, h: 1 });

describe('rebaseDocument', () => {
  it('repeats changed settings, new and removed nodes and wires', () => {
    const doc: FlowDocument = { nodes: nodes(node('a', 5, { p: 1, q: 1 }), node('b'), node('own')), connections: [wire('a', 'b'), wire('b', 'own')] };
    const before: FlowDocument = { nodes: nodes(node('a', 0, { p: 1, q: 2 }), node('b')), connections: [wire('a', 'b')] };
    const after: FlowDocument = { nodes: nodes(node('a', 0, { p: 3, q: 2 }), node('c')), connections: [wire('a', 'c')] };
    expect(rebaseDocument(doc, before, after)).toEqual({ nodes: nodes(node('a', 5, { p: 3, q: 1 }), node('own'), node('c')), connections: [wire('a', 'c')] });
  });

  it('does not bring back what the document does not have', () => {
    const before: FlowDocument = { nodes: nodes(node('a'), node('b')), connections: [] };
    const after: FlowDocument = { nodes: nodes(node('a'), node('b', 7)), connections: [wire('a', 'b')] };
    const doc: FlowDocument = { nodes: nodes(node('a')), connections: [] };
    expect(rebaseDocument(doc, before, after)).toEqual(doc);
  });

  it('repeats memberships and keeps each item in one group', () => {
    const all = nodes(node('a'), node('b'));
    const doc: FlowDocument = { nodes: all, connections: [], groups: { g: group('g', 'a', 'b') } };
    const before: FlowDocument = { nodes: all, connections: [] };
    const after: FlowDocument = { nodes: all, connections: [], groups: { h: group('h', 'a') } };
    const { groups } = rebaseDocument(doc, before, after);
    expect([groups!.g.nodes, groups!.h.nodes]).toEqual([['b'], ['a']]);
  });
});
