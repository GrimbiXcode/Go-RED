import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import type { Subflow } from '../types/generated';
import type { FlowNode } from '../types/flow';
import {
  IN_NODE,
  OUT_NODE,
  envFromConfig,
  flowToSubflow,
  isHiddenType,
  placeableTypes,
  mergeNodeTypes,
  outNodeId,
  planSubflowFromSelection,
  replaceWithInstance,
  subflowIdOf,
  subflowNodeType,
  subflowToFlow,
} from '../lib/subflows';
import { type FlowDocument, groupItems, moveGroup, nodesInGroup, removeNodes, ungroup, updateGroup, GROUP_PADDING } from '../lib/flowDocument';
import { groupContents, groupsToCanvasNodes } from '../components/FlowCanvas';
import { NodePalette } from '../components/NodePalette';

function node(id: string, x = 0, y = 0, type = 'change'): FlowNode {
  return { id, type, name: '', position: { x, y }, config: {}, disabled: false };
}

function makeSubflow(overrides: Partial<Subflow> = {}): Subflow {
  return {
    id: 'sf1',
    name: 'Double',
    nodes: { c: node('c', 200, 40) },
    connections: [
      { id: 'w1', sourceNode: IN_NODE, sourcePort: '', targetNode: 'c', targetPort: 'input' },
      { id: 'w2', sourceNode: 'c', sourcePort: 'output', targetNode: OUT_NODE, targetPort: '1' },
    ],
    inputs: [{ x: 20, y: 40 }],
    outputs: [
      { x: 400, y: 40 },
      { x: 400, y: 100, label: 'second' },
    ],
    env: [{ name: 'FACTOR', type: 'num', value: '2' }],
    ...overrides,
  };
}

describe('subflow working copy', () => {
  it('turns ports into pseudo nodes and back without loss', () => {
    const sf = makeSubflow();
    const flow = subflowToFlow(sf);
    expect(Object.keys(flow.nodes).sort()).toEqual(['$in', '$out:0', '$out:1', 'c']);
    expect(flow.nodes[outNodeId(1)].name).toBe('second');
    expect(flow.connections.find((c) => c.id === 'w2')).toMatchObject({ targetNode: '$out:1', targetPort: 'input' });
    expect(flow.connections.find((c) => c.id === 'w1')).toMatchObject({ sourceNode: IN_NODE, sourcePort: 'output' });

    const back = flowToSubflow(flow, sf);
    expect(back.nodes).toEqual(sf.nodes);
    expect(back.connections).toEqual(sf.connections);
    expect(back.inputs).toEqual(sf.inputs);
    expect(back.outputs).toEqual(sf.outputs);
    expect(back.env).toEqual(sf.env);
  });

  it('drops wires to outputs and from an input that no longer exist', () => {
    const sf = makeSubflow();
    const flow = subflowToFlow(sf);
    delete flow.nodes[IN_NODE];
    delete flow.nodes[outNodeId(1)];
    const back = flowToSubflow(flow, sf);
    expect(back.inputs).toEqual([]);
    expect(back.outputs).toHaveLength(1);
    expect(back.connections).toEqual([]);
  });

  it('describes instances as a node type with one input, numbered outputs and an env list', () => {
    const meta = subflowNodeType(makeSubflow());
    expect(meta.type).toBe('subflow:sf1');
    expect(meta.inputs.map((p) => p.id)).toEqual(['input']);
    expect(meta.outputs.map((p) => p.id)).toEqual(['0', '1']);
    expect(meta.outputs[1].name).toBe('second');
    expect(meta.configSchema.properties.env.widget).toBe('list');
    expect(meta.configSchema.properties.env.description).toContain('FACTOR');
    expect(subflowIdOf('subflow:sf1')).toBe('sf1');
    expect(subflowIdOf('subflow:')).toBeNull();
    expect(subflowIdOf('change')).toBeNull();
  });

  it('merges server types, hidden pseudo types and one type per subflow', () => {
    const types = mergeNodeTypes([], [makeSubflow()]).map((t) => t.type);
    expect(types).toEqual(['subflow-in', 'subflow-out', 'subflow:sf1']);
    expect(types.filter((t) => !isHiddenType(t))).toEqual(['subflow:sf1']);
  });

  it('reads env lists from the list widget, dropping unnamed rows', () => {
    expect(envFromConfig([{ name: ' A ', value: 1 }, { name: '' }, null, { name: 'B', type: 'json', value: '{}' }])).toEqual([
      { name: 'A', type: 'str', value: '1' },
      { name: 'B', type: 'json', value: '{}' },
    ]);
    expect(envFromConfig('nope')).toEqual([]);
  });
});

describe('subflow from selection', () => {
  const doc = () => ({
    nodes: { a: node('a', 0, 0, 'inject'), b: node('b', 200, 0), c: node('c', 400, 0), d: node('d', 600, 0, 'debug') },
    connections: [
      { id: 'ab', sourceNode: 'a', sourcePort: 'output', targetNode: 'b', targetPort: 'input' },
      { id: 'bc', sourceNode: 'b', sourcePort: 'output', targetNode: 'c', targetPort: 'input' },
      { id: 'cd', sourceNode: 'c', sourcePort: 'output', targetNode: 'd', targetPort: 'input' },
      { id: 'cd2', sourceNode: 'c', sourcePort: 'output', targetNode: 'a', targetPort: 'input' },
    ],
  });

  it('keeps inner wires, turns entries into the input and each wired port into one output', () => {
    const plan = planSubflowFromSelection(doc(), ['b', 'c'])!;
    expect(Object.keys(plan.nodes).sort()).toEqual(['b', 'c']);
    expect(plan.inputs).toHaveLength(1);
    expect(plan.outputs).toHaveLength(1);
    expect(plan.connections.map((c) => [c.sourceNode, c.targetNode, c.targetPort])).toEqual([
      ['b', 'c', 'input'],
      ['c', OUT_NODE, '0'],
      [IN_NODE, 'b', 'input'],
    ]);
    expect(plan.position).toEqual({ x: 200, y: 0 });

    let n = 0;
    const replaced = replaceWithInstance(doc(), plan, node('i', 200, 0, 'subflow:sf'), () => `w${n++}`);
    expect(Object.keys(replaced.nodes).sort()).toEqual(['a', 'd', 'i']);
    expect(replaced.connections.map((c) => [c.sourceNode, c.sourcePort, c.targetNode])).toEqual([
      ['a', 'output', 'i'],
      ['i', '0', 'd'],
      ['i', '0', 'a'],
    ]);
  });

  it('refuses an empty selection and pseudo nodes', () => {
    expect(planSubflowFromSelection(doc(), [])).toBeNull();
    expect(planSubflowFromSelection({ nodes: { [IN_NODE]: node(IN_NODE) }, connections: [] }, [IN_NODE])).toBeNull();
  });
});

describe('groups', () => {
  const base = (): FlowDocument => ({
    nodes: { a: node('a', 0, 0), b: node('b', 200, 100), c: node('c', 600, 0) },
    connections: [],
  });

  it('groups nodes in a frame that fits them, nests groups and ungroups again', () => {
    const grouped = groupItems(base(), ['a', 'b'], 'g1', 'Frame')!;
    const g = grouped.groups!.g1;
    expect(g.nodes).toEqual(['a', 'b']);
    expect(g.x).toBe(-GROUP_PADDING);
    expect(g.w).toBeGreaterThan(200);

    const nested = groupItems(grouped, ['g1', 'c'], 'g2')!;
    expect(nested.groups!.g2.nodes).toEqual(['g1', 'c']);
    expect(nodesInGroup(nested, 'g2').sort()).toEqual(['a', 'b', 'c']);
    expect(groupContents(nested.groups!, 'g2')).toEqual(['group:g1', 'a', 'b', 'c']);

    const frames = groupsToCanvasNodes(nested.groups);
    expect(frames.map((f) => f.id)).toEqual(['group:g2', 'group:g1']);

    const flat = ungroup(nested, 'g2')!;
    expect(Object.keys(flat.groups!)).toEqual(['g1']);
  });

  it('moves a group with its contents and drops removed members and empty groups', () => {
    const grouped = groupItems(base(), ['a', 'b'], 'g1')!;
    const moved = moveGroup(grouped, 'g1', 40, 20)!;
    expect(moved.nodes.a.position).toEqual({ x: 40, y: 20 });
    expect(moved.nodes.c.position).toEqual({ x: 600, y: 0 });
    expect(moved.groups!.g1.x).toBe(grouped.groups!.g1.x + 40);

    const fewer = removeNodes(moved, ['a'])!;
    expect(fewer.groups!.g1.nodes).toEqual(['b']);
    const none = removeNodes(fewer, ['b'])!;
    expect(none.groups?.g1).toBeUndefined();
  });

  it('updates name and env', () => {
    const grouped = groupItems(base(), ['a'], 'g1')!;
    const next = updateGroup(grouped, 'g1', { name: 'N', env: [{ name: 'X', type: 'str', value: '1' }] })!;
    expect(next.groups!.g1).toMatchObject({ name: 'N', env: [{ name: 'X' }] });
  });
});

describe('placeableTypes', () => {
  it('leaves out pseudo nodes and every subflow that would contain itself', () => {
    const placing = (id: string, inner?: string) =>
      makeSubflow({ id, nodes: inner ? { x: { id: 'x', type: `subflow:${inner}`, name: '', position: { x: 0, y: 0 }, config: {}, disabled: false } } : {} });
    const subflows = [placing('outer', 'middle'), placing('middle', 'open'), placing('open'), placing('free')];
    const types = mergeNodeTypes([], subflows);
    expect(placeableTypes(types, subflows, 'open').map((type) => type.type)).toEqual(['subflow:free']);
    expect(placeableTypes(types, subflows, null)).toHaveLength(4);
    // What the administrator blocked cannot be added.
    expect(placeableTypes(types.map((type, i) => ({ ...type, blocked: i === types.length - 1 })), subflows, null)).toHaveLength(3);
  });
});

describe('NodePalette subflows', () => {
  it('hides pseudo types and offers new, edit and delete for subflows', () => {
    const onCreate = vi.fn();
    const onEdit = vi.fn();
    const onDelete = vi.fn();
    render(<NodePalette nodeTypes={mergeNodeTypes([], [makeSubflow()])} loading={false} subflowActions={{ onCreate, onEdit, onDelete }} />);
    expect(screen.queryByTestId('palette-node-subflow-in')).not.toBeInTheDocument();
    expect(screen.getByTestId('palette-node-subflow:sf1')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('palette-new-subflow'));
    fireEvent.click(screen.getByTestId('palette-edit-sf1'));
    fireEvent.click(screen.getByTestId('palette-delete-sf1'));
    expect(onCreate).toHaveBeenCalledTimes(1);
    expect(onEdit).toHaveBeenCalledTimes(1);
    expect(onEdit).toHaveBeenCalledWith('sf1');
    expect(onDelete).toHaveBeenCalledWith('sf1');
  });
});
