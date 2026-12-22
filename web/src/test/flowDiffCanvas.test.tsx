import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import i18n from '../i18n';
import { FlowDiffCanvas, buildDiffModel, type FlowDiffCanvasProps } from '../components/FlowDiffCanvas';
import { diffFlows, type FlowVersion } from '../lib/flowDiff';
import { subflowToFlow } from '../lib/subflows';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { FlowNode } from '../types/flow';
import type { NodeMetadata } from '../types/node';
import type { Subflow } from '../types/generated';

const node = (id: string, x: number, y: number, patch: Partial<FlowNode> = {}): FlowNode => ({ id, type: 'function', name: id, position: { x, y }, config: {}, disabled: false, ...patch });
const wire = (sourceNode: string, targetNode: string, sourcePort = 'output') => ({ id: `${sourceNode}-${targetNode}`, sourceNode, sourcePort, targetNode, targetPort: 'input' });
const version = (nodes: FlowNode[], patch: Partial<FlowVersion> = {}): FlowVersion => ({ name: 'F', nodes: Object.fromEntries(nodes.map((n) => [n.id, n])), connections: [], ...patch });
const port = (id: string) => ({ id, name: '', description: '', required: false });
const type = (name: string, patch: Partial<NodeMetadata> = {}): NodeMetadata =>
  ({ id: name, type: name, name, description: '', category: 'function', inputs: [port('input')], outputs: [port('output')], configSchema: { properties: {}, required: [] }, icon: '', tags: [], ...patch }) as NodeMetadata;

const types = [type('function'), type('switch', { outputs: [], outputsFrom: { property: 'rules' } })];
const registry = Object.fromEntries(types.map((t) => [t.type, t]));
const t = i18n.t.bind(i18n) as (key: string) => string;
const model = (before: FlowVersion, after: FlowVersion) => buildDiffModel(before, after, diffFlows(before, after, types), registry, t);

const before = version([node('same', 0, 0), node('edited', 200, 0, { config: { code: 'a' } }), node('gone', 400, 0), node('shifted', 0, 300)], { connections: [wire('same', 'edited'), wire('edited', 'gone')] });
const after = version([node('same', 0, 0), node('edited', 200, 0, { config: { code: 'b' } }), node('fresh', 400, 0), node('shifted', 300, 300)], {
  connections: [wire('same', 'edited'), wire('edited', 'fresh'), wire('same', 'shifted')],
});

describe('buildDiffModel', () => {
  it('draws the union, keeps a removed node readable and lists what moved last', () => {
    const { nodes, ghosts, edges, steps } = model(before, after);
    expect(nodes.map((n) => n.id).sort()).toEqual(['edited', 'fresh', 'gone', 'same', 'shifted']);
    expect(nodes.find((n) => n.id === 'gone')!.position.y).toBeGreaterThan(36); // `fresh` took its place
    expect(ghosts.map((g) => [g.data.of, g.position.x, g.data.dx, g.data.always])).toEqual([['shifted', 0, 300, true]]);
    // The wires of `gone` and `fresh` belong to these nodes; only the third is a change of its own.
    expect(steps.map((s) => [s.label, s.kind])).toEqual([
      ['same → shifted', 'added'],
      ['edited', 'changed'],
      ['fresh', 'added'],
      ['gone', 'removed'],
      ['shifted', 'moved'],
    ]);
    expect(edges.map((e) => e.ariaLabel)).toEqual(['same → edited', 'edited → gone, removed', 'edited → fresh, added', 'same → shifted, added']);
  });

  it('keeps ports that only a removed wire uses', () => {
    const rules = (n: number) => ({ config: { rules: Array.from({ length: n }, () => ({})) } });
    const { nodes } = model(version([node('s', 0, 0, { type: 'switch', ...rules(3) }), node('d', 200, 0)], { connections: [wire('s', 'd', '2')] }), version([node('s', 0, 0, { type: 'switch', ...rules(1) }), node('d', 200, 0)]));
    expect((nodes.find((n) => n.id === 's')!.data as { outputs: { id: string }[] }).outputs.map((p) => p.id)).toEqual(['0', '1', '2']);
  });

  it('shows no old places when half the flow moved, and none for a nudge', () => {
    const many = Array.from({ length: 12 }, (_, i) => node(`n${i}`, 0, i * 60));
    const move = (dx: number) => version(many.map((n) => ({ ...n, position: { x: dx, y: n.position.y } })));
    expect(model(version(many), move(200)).ghosts.some((g) => g.data.always)).toBe(false);
    expect(model(version(many), move(20)).ghosts).toEqual([]);
  });

  it('draws groups and the inputs and outputs of subflows', () => {
    const group = { id: 'g', name: 'Box', nodes: ['same'], x: 0, y: 0, w: 100, h: 80 };
    const grouped = model(version([node('same', 10, 10)]), version([node('same', 10, 10)], { groups: { g: group } }));
    expect(grouped.nodes[0]).toMatchObject({ id: 'group:g', ariaLabel: 'Box, added' });
    expect(grouped.steps.map((s) => s.key)).toEqual(['group:g']);

    const sf = { id: 's', name: 'S', nodes: {}, connections: [], inputs: [{ x: 0, y: 0 }], outputs: [] } as unknown as Subflow;
    const out = { ...sf, outputs: [{ x: 200, y: 0 }], connections: [{ id: 'c', sourceNode: '$in', sourcePort: '', targetNode: '$out', targetPort: '0' }] } as Subflow;
    const sub = model(subflowToFlow(sf), subflowToFlow(out));
    expect(sub.steps.map((s) => [s.key, s.kind])).toEqual([['$out:0', 'added']]);
    expect(sub.edges).toHaveLength(1);
  });
});

describe('FlowDiffCanvas', () => {
  const show = (props: Partial<FlowDiffCanvasProps> = {}) => {
    const all = { before, after, diff: diffFlows(before, after, types), ...props };
    const view = render(<FlowDiffCanvas {...all} />);
    return { ...view, update: (more: Partial<FlowDiffCanvasProps>) => view.rerender(<FlowDiffCanvas {...all} {...more} />) };
  };
  const viewport = () => document.querySelector<HTMLElement>('.react-flow__viewport')!.style.transform;
  const next = () => fireEvent.click(screen.getByRole('button', { name: 'Next change' }));

  beforeEach(() => {
    useNodeTypesStore.setState({ nodeTypes: types });
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(800);
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(400);
    window.matchMedia = vi.fn().mockReturnValue({ matches: true }) as unknown as typeof window.matchMedia;
  });
  afterEach(() => {
    delete (window as Partial<Window>).matchMedia;
  });

  it('names every change, not by color alone', () => {
    show();
    for (const name of ['edited, changed', 'fresh, added', 'gone, removed', 'shifted, moved']) {
      expect(within(screen.getByRole('button', { name })).getByTestId('diff-mark')).toBeInTheDocument();
    }
    expect(within(screen.getByRole('img', { name: 'same' })).queryByTestId('diff-mark')).toBeNull();
  });

  it('steps through the changes, centers them and shows the properties of the selected one', async () => {
    const onSelect = vi.fn();
    const unset = 'translate(0px,0px) scale(1)';
    show({ onSelect });
    expect(screen.getByTestId('diff-counter')).toHaveTextContent('– / 5');
    await waitFor(() => expect(viewport()).not.toBe(unset)); // the changes fitted
    const first = viewport();
    next(); // a wire
    expect(onSelect).toHaveBeenLastCalledWith(null);
    next();
    expect(screen.getByTestId('diff-counter')).toHaveTextContent('2 / 5');
    expect(onSelect).toHaveBeenLastCalledWith('edited');
    await waitFor(() => expect(viewport()).not.toBe(first));
    expect(screen.getByTestId('diff-selection')).toHaveTextContent('code');
    fireEvent.click(screen.getByRole('button', { name: 'Previous change' }));
    fireEvent.click(screen.getByRole('button', { name: 'Previous change' }));
    expect(screen.getByTestId('diff-counter')).toHaveTextContent('5 / 5');
  });

  it('selects a changed node by click or Enter, and nothing by a click on another', () => {
    const onSelect = vi.fn();
    show({ onSelect });
    fireEvent.click(screen.getByRole('button', { name: 'edited, changed' }));
    expect(onSelect).toHaveBeenLastCalledWith('edited');
    fireEvent.click(screen.getByRole('img', { name: 'same' }));
    expect(onSelect).toHaveBeenLastCalledWith(null);
    expect(screen.queryByTestId('diff-selection')).toBeNull();
    fireEvent.keyDown(screen.getByRole('button', { name: 'gone, removed' }), { key: 'Enter' });
    expect(onSelect).toHaveBeenLastCalledWith('gone');
  });

  it('follows the selected prop', () => {
    const { update } = show({ selected: null });
    update({ selected: 'edited' });
    expect(screen.getByTestId('diff-counter')).toHaveTextContent('2 / 5');
    update({ selected: null });
    expect(screen.getByTestId('diff-counter')).toHaveTextContent('– / 5');
  });

  it('changes no flow and keeps its keys from the editor, except Escape', () => {
    const state = useFlowStore.getState();
    const onKey = vi.fn();
    window.addEventListener('keydown', onKey);
    show();
    const target = screen.getByRole('button', { name: 'edited, changed' });
    fireEvent.click(target);
    fireEvent.keyDown(target, { key: 'Delete' });
    expect(onKey).not.toHaveBeenCalled();
    fireEvent.keyDown(target, { key: 'Escape' });
    expect(onKey).toHaveBeenCalledTimes(1);
    window.removeEventListener('keydown', onKey);
    expect(target).toBeInTheDocument();
    expect(useFlowStore.getState()).toBe(state);
  });

  it('has no change buttons when nothing changed', () => {
    show({ before, after: before, diff: diffFlows(before, before) });
    expect(screen.queryByTestId('diff-counter')).toBeNull();
    expect(screen.getByRole('img', { name: 'same' })).toBeInTheDocument();
  });
});
