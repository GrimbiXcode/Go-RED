import type { FlowNode, NodeConnection } from '../types/flow';
import type { NodeMetadata } from '../types/node';
import type { Group } from '../types/generated';
import { defaultOf } from '../schema/properties';

/** What differs between two versions of a flow, for the dialogs that compare them. */

export interface PropertyChange {
  property: string;
  before: unknown;
  after: unknown;
  /** A secret changed; its values are never shown. */
  secret?: boolean;
}

export type ChangeKind = 'added' | 'removed' | 'changed' | 'moved';

export interface NodeChange {
  kind: ChangeKind;
  node: FlowNode;
  properties: PropertyChange[];
}

export interface FlowDiff {
  nodes: NodeChange[];
  wires: { added: NodeConnection[]; removed: NodeConnection[] };
  groups: { kind: ChangeKind; group: Group }[];
  /** Changes of the flow itself (name, description, limits, environment). */
  settings: PropertyChange[];
}

export interface FlowVersion {
  name: string;
  description?: string;
  nodes: Record<string, FlowNode>;
  connections: NodeConnection[];
  groups?: Record<string, Group>;
  config?: unknown;
}

/** JSON with sorted keys, so the order of properties makes no difference. */
function canonical(value: unknown): string {
  return JSON.stringify(value, (_, item) =>
    item && typeof item === 'object' && !Array.isArray(item) ? Object.fromEntries(Object.entries(item).sort(([a], [b]) => (a < b ? -1 : 1))) : item
  ) ?? '';
}

/** Equal but for the order of properties. */
export const same = (a: unknown, b: unknown) => canonical(a) === canonical(b);
const text = (value: unknown) => (value === undefined || value === null ? '' : value);

function nodeChanges(before: FlowNode, after: FlowNode, secrets: string[], metadata?: NodeMetadata): PropertyChange[] {
  const changes: PropertyChange[] = [];
  if (before.type !== after.type) changes.push({ property: 'type', before: before.type, after: after.type });
  if (text(before.name) !== text(after.name)) changes.push({ property: 'name', before: before.name, after: after.name });
  if (text(before.description) !== text(after.description)) changes.push({ property: 'description', before: before.description, after: after.description });
  if (!!before.disabled !== !!after.disabled) changes.push({ property: 'disabled', before: !!before.disabled, after: !!after.disabled });
  if (text(before.processing) !== text(after.processing)) changes.push({ property: 'processing', before: before.processing || 'auto', after: after.processing || 'auto' });
  const old = before.config || {};
  const now = after.config || {};
  for (const key of [...new Set([...Object.keys(old), ...Object.keys(now)])].sort()) {
    if (secrets.includes(key)) {
      changes.push({ property: key, before: undefined, after: undefined, secret: true });
      continue;
    }
    if (same(old[key], now[key])) continue;
    // The edit tray writes defaults out; that changes nothing.
    const property = metadata?.configSchema?.properties?.[key];
    if (property && (old[key] === undefined || now[key] === undefined) && same(old[key] ?? now[key], defaultOf(property))) continue;
    changes.push({ property: key, before: old[key], after: now[key] });
  }
  return changes;
}

const wireKey = (c: NodeConnection) => [c.sourceNode, c.sourcePort || 'output', c.targetNode, c.targetPort || 'input'].join('\u0000');

const KIND_ORDER: ChangeKind[] = ['added', 'removed', 'changed', 'moved'];

export function diffFlows(before: FlowVersion, after: FlowVersion, nodeTypes: NodeMetadata[] = [], changedSecrets: Record<string, string[]> = {}): FlowDiff {
  const types = new Map(nodeTypes.map((type) => [type.type, type]));
  const nodes: NodeChange[] = [];
  for (const node of Object.values(after.nodes)) {
    const old = before.nodes[node.id];
    if (!old) {
      nodes.push({ kind: 'added', node, properties: [] });
      continue;
    }
    const properties = nodeChanges(old, node, changedSecrets[node.id] || [], types.get(node.type));
    if (properties.length > 0) nodes.push({ kind: 'changed', node, properties });
    else if (!same(old.position, node.position)) nodes.push({ kind: 'moved', node, properties: [] });
  }
  for (const node of Object.values(before.nodes)) if (!after.nodes[node.id]) nodes.push({ kind: 'removed', node, properties: [] });
  nodes.sort((a, b) => KIND_ORDER.indexOf(a.kind) - KIND_ORDER.indexOf(b.kind) || (a.node.name || a.node.type).localeCompare(b.node.name || b.node.type));

  const oldWires = new Set(before.connections.map(wireKey));
  const newWires = new Set(after.connections.map(wireKey));

  const groups: FlowDiff['groups'] = [];
  const oldGroups = before.groups || {};
  const newGroups = after.groups || {};
  const geometry = ({ x, y, w, h }: Group) => [x, y, w, h];
  const content = ({ name, nodes: members, style, env }: Group) => ({ name: name || '', members, style: style || {}, env: env || [] });
  for (const group of Object.values(newGroups)) {
    const old = oldGroups[group.id];
    if (!old) groups.push({ kind: 'added', group });
    else if (!same(content(old), content(group))) groups.push({ kind: 'changed', group });
    else if (!same(geometry(old), geometry(group))) groups.push({ kind: 'moved', group });
  }
  for (const group of Object.values(oldGroups)) if (!newGroups[group.id]) groups.push({ kind: 'removed', group });

  const settings: PropertyChange[] = [];
  if (before.name !== after.name) settings.push({ property: 'name', before: before.name, after: after.name });
  if (text(before.description) !== text(after.description)) settings.push({ property: 'description', before: before.description, after: after.description });
  if (!same(before.config || {}, after.config || {})) settings.push({ property: 'config', before: before.config, after: after.config });

  return {
    nodes,
    wires: { added: after.connections.filter((c) => !oldWires.has(wireKey(c))), removed: before.connections.filter((c) => !newWires.has(wireKey(c))) },
    groups,
    settings,
  };
}

export function isEmptyDiff(diff: FlowDiff): boolean {
  return diff.nodes.length + diff.wires.added.length + diff.wires.removed.length + diff.groups.length + diff.settings.length === 0;
}

export interface DiffLine {
  kind: 'same' | 'added' | 'removed' | 'gap';
  text: string;
}

const MAX_LCS = 400;
const CONTEXT = 2;

/** Line diff of two texts; unchanged stretches are cut to a little context around the changes. */
export function diffLines(before: string, after: string): DiffLine[] {
  const a = before.split('\n');
  const b = after.split('\n');
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  const midA = a.slice(start, endA);
  const midB = b.slice(start, endB);
  const lines: DiffLine[] = a.slice(0, start).map((line) => ({ kind: 'same', text: line }));
  if (midA.length > MAX_LCS || midB.length > MAX_LCS) {
    lines.push(...midA.map((line) => ({ kind: 'removed' as const, text: line })), ...midB.map((line) => ({ kind: 'added' as const, text: line })));
  } else {
    const lengths = Array.from({ length: midA.length + 1 }, () => new Uint16Array(midB.length + 1));
    for (let i = midA.length - 1; i >= 0; i--) {
      for (let j = midB.length - 1; j >= 0; j--) lengths[i][j] = midA[i] === midB[j] ? lengths[i + 1][j + 1] + 1 : Math.max(lengths[i + 1][j], lengths[i][j + 1]);
    }
    let i = 0;
    let j = 0;
    while (i < midA.length || j < midB.length) {
      if (i < midA.length && j < midB.length && midA[i] === midB[j]) {
        lines.push({ kind: 'same', text: midA[i] });
        i++;
        j++;
      } else if (i < midA.length && (j >= midB.length || lengths[i + 1][j] >= lengths[i][j + 1])) lines.push({ kind: 'removed', text: midA[i++] });
      else lines.push({ kind: 'added', text: midB[j++] });
    }
  }
  lines.push(...a.slice(endA).map((line) => ({ kind: 'same' as const, text: line })));

  const keep = lines.map((_, index) => lines.slice(Math.max(0, index - CONTEXT), index + CONTEXT + 1).some((line) => line.kind !== 'same'));
  const out: DiffLine[] = [];
  lines.forEach((line, index) => {
    if (keep[index]) out.push(line);
    else if (out[out.length - 1]?.kind !== 'gap') out.push({ kind: 'gap', text: '' });
  });
  return out;
}
