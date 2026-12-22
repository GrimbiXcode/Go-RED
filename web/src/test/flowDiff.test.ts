import { describe, it, expect } from 'vitest';
import { diffFlows, diffLines, isEmptyDiff, type FlowVersion } from '../lib/flowDiff';
import { formatWeekdays, parseWeekdays } from '../lib/weekdays';
import { withConfigNodes } from '../lib/configNodes';
import { materializeClip } from '../lib/clipboard';
import type { FlowNode } from '../types/flow';
import type { NodeMetadata } from '../types/node';

const node = (id: string, patch: Partial<FlowNode> = {}): FlowNode => ({ id, type: 'function', name: id, position: { x: 0, y: 0 }, config: {}, disabled: false, ...patch });
const version = (nodes: FlowNode[], patch: Partial<FlowVersion> = {}): FlowVersion => ({
  name: 'Flow',
  nodes: Object.fromEntries(nodes.map((n) => [n.id, n])),
  connections: [],
  ...patch,
});
const wire = (id: string, sourceNode: string, targetNode: string) => ({ id, sourceNode, sourcePort: 'output', targetNode, targetPort: 'input' });
const meta = (type: string, category: string, properties = {}) => ({ type, category, configSchema: { properties } }) as unknown as NodeMetadata;

describe('diffFlows', () => {
  it('finds nothing between equal versions, whatever the key order and wire ids', () => {
    const before = version([node('a', { config: { x: { p: 1, q: 2 } } }), node('b')], { connections: [wire('1', 'a', 'b')] });
    const after = version([node('a', { config: { x: { q: 2, p: 1 } } }), node('b')], { connections: [wire('2', 'a', 'b')] });
    expect(isEmptyDiff(diffFlows(before, after))).toBe(true);
  });

  it('tells added, removed, changed and moved nodes and wires apart', () => {
    const before = version([node('gone'), node('moved'), node('edited', { config: { code: 'a' } })], { connections: [wire('1', 'gone', 'moved')] });
    const after = version([node('new'), node('moved', { position: { x: 5, y: 0 } }), node('edited', { config: { code: 'b' }, position: { x: 9, y: 9 }, disabled: true })], {
      connections: [wire('2', 'new', 'moved')],
    });
    const diff = diffFlows(before, after);
    expect(diff.nodes.map((n) => [n.kind, n.node.id])).toEqual([
      ['added', 'new'],
      ['removed', 'gone'],
      ['changed', 'edited'],
      ['moved', 'moved'],
    ]);
    expect(diff.nodes[2].properties).toEqual([
      { property: 'disabled', before: false, after: true },
      { property: 'code', before: 'a', after: 'b' },
    ]);
    expect([diff.wires.added.length, diff.wires.removed.length]).toEqual([1, 1]);
  });

  it('ignores written-out defaults and names changed secrets', () => {
    const types = [meta('function', 'function', { timeout: { type: 'number', default: 0 } })];
    const before = version([node('a', { config: { password: '__PWRD__' } })]);
    const after = version([node('a', { config: { password: '__PWRD__', timeout: 0 } })]);
    expect(isEmptyDiff(diffFlows(before, after, types))).toBe(true);
    expect(diffFlows(before, after, types, { a: ['password'] }).nodes[0].properties).toEqual([{ property: 'password', before: undefined, after: undefined, secret: true }]);
  });

  it('diffs lines with a little context', () => {
    const before = ['1', '2', '3', '4', '5', '6', '7'].join('\n');
    const after = ['1', '2', '3', '4', 'five', '6', '7'].join('\n');
    expect(diffLines(before, after).map((l) => `${l.kind}:${l.text}`)).toEqual(['gap:', 'same:3', 'same:4', 'removed:5', 'added:five', 'same:6', 'same:7']);
  });
});

describe('weekdays', () => {
  it.each([
    ['*', [0, 1, 2, 3, 4, 5, 6], '*'],
    ['', [0, 1, 2, 3, 4, 5, 6], '*'],
    ['1-5', [1, 2, 3, 4, 5], '1-5'],
    ['6,7', [0, 6], '0,6'],
    ['1,2,4', [1, 2, 4], '1,2,4'],
  ])('reads %s', (list, days, written) => {
    const parsed = parseWeekdays(list)!;
    expect([...parsed].sort()).toEqual(days);
    expect(formatWeekdays(parsed)).toBe(written);
  });

  it('leaves lists alone that checkboxes cannot show', () => {
    expect(parseWeekdays('1#2')).toBeNull();
    expect(parseWeekdays('MON')).toBeNull();
    expect(parseWeekdays('5-1')).toBeNull();
  });
});

describe('config nodes in clips', () => {
  const nodes = {
    out: node('out', { type: 'mqtt out', config: { broker: 'broker' } }),
    broker: node('broker', { type: 'mqtt-broker', config: { tls: 'tls' } }),
    tls: node('tls', { type: 'tls-config' }),
    link: node('link', { config: { target: 'out' } }),
  };

  it('come along with the nodes that use them, at any depth', () => {
    const types = [meta('mqtt-broker', 'config'), meta('tls-config', 'config'), meta('mqtt out', 'network')];
    expect(withConfigNodes(nodes, ['out'], types)).toEqual(['out', 'broker', 'tls']);
    expect(withConfigNodes(nodes, ['link'], types)).toEqual(['link']);
  });

  it('are referred to by their new ids after a paste', () => {
    let n = 0;
    const { nodes: pasted } = materializeClip({ version: 1, nodes: [nodes.out, nodes.broker], connections: [] }, { x: 0, y: 0 }, () => `new${n++}`);
    expect(pasted[0].config.broker).toBe(pasted[1].id);
    expect(pasted[1].config.tls).toBe('tls');
  });
});
