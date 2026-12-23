import type { FlowNode, NodeConnection } from '../types/flow';
import type { EnvVar, Group } from '../types/generated';
import { generateId } from '../utils/id';
import { NODE_HEIGHT, NODE_WIDTH } from './layout';

/**
 * Pure edit operations on the editable part of a flow.
 *
 * Every operation takes the current document and returns the next one, or
 * `null` when the edit would change nothing (so the store records no undo
 * step and schedules no save). Inputs are never mutated. Ids for new
 * connections come from `newId`, which tests replace with a deterministic
 * generator. The store (`store/flowStore.ts`) wraps each call in one undo
 * step plus an autosave.
 */

/** The editable part of a flow: what undo/redo and autosave operate on. */
export interface FlowDocument {
  nodes: Record<string, FlowNode>;
  connections: NodeConnection[];
  /** Frames around nodes (and nested groups); absent when the flow has none. */
  groups?: Record<string, Group>;
}

export interface NodeMove {
  id: string;
  position: { x: number; y: number };
}

/** The node fields the edit tray and the selection commands change. */
export type NodePatch = Partial<Pick<FlowNode, 'name' | 'config' | 'disabled' | 'description' | 'processing'>>;

/** Side effects an edit may carry: connections that no longer have a port. */
export interface UpdateNodeOptions {
  removeConnections?: string[];
}

export type IdGenerator = () => string;

/**
 * Settings a new node starts with. An inject node without repeat is one from
 * before the repeat modes and means an interval, so "never" is written out.
 */
const NEW_NODE_CONFIG: Record<string, Record<string, unknown>> = { inject: { repeat: 'none' } };

/** A new, enabled node; its config is empty but for NEW_NODE_CONFIG. */
export function createNode(id: string, type: string, position: { x: number; y: number }, name = ''): FlowNode {
  return { id, type, name, position, config: { ...NEW_NODE_CONFIG[type] }, disabled: false };
}

/** Same endpoints and ports; missing ports count as `output`/`input`. */
export function isSameConnection(a: Omit<NodeConnection, 'id'>, b: Omit<NodeConnection, 'id'>): boolean {
  return (
    a.sourceNode === b.sourceNode &&
    a.targetNode === b.targetNode &&
    (a.sourcePort || 'output') === (b.sourcePort || 'output') &&
    (a.targetPort || 'input') === (b.targetPort || 'input')
  );
}

export function addNode(doc: FlowDocument, node: FlowNode): FlowDocument | null {
  if (node.id in doc.nodes) return null;
  return { ...doc, nodes: { ...doc.nodes, [node.id]: node } };
}

/**
 * Adds nodes that keep their ids (paste, duplicate) and the connections
 * between known nodes that do not exist yet. Nodes whose id is taken are
 * skipped; `ids` lists the ones added.
 */
export function addNodes(doc: FlowDocument, incoming: FlowNode[], connections: NodeConnection[]): { doc: FlowDocument; ids: string[] } | null {
  const nodes = { ...doc.nodes };
  const ids: string[] = [];
  for (const node of incoming) {
    if (node.id in nodes) continue;
    nodes[node.id] = node;
    ids.push(node.id);
  }
  if (ids.length === 0) return null;
  const added = connections.filter((c) => c.sourceNode in nodes && c.targetNode in nodes && !doc.connections.some((e) => isSameConnection(c, e)));
  return { doc: { ...doc, nodes, connections: [...doc.connections, ...added] }, ids };
}

/**
 * Removes nodes, every connection touching them and their group
 * memberships; groups left empty go too. Ids in `keep` (a subflow's input
 * and output nodes) are never removed.
 */
export function removeNodes(doc: FlowDocument, ids: string[], keep: (id: string) => boolean = () => false): FlowDocument | null {
  const remove = new Set(ids.filter((id) => id in doc.nodes && !keep(id)));
  if (remove.size === 0) return null;
  const nodes: Record<string, FlowNode> = {};
  for (const [id, node] of Object.entries(doc.nodes)) {
    if (!remove.has(id)) nodes[id] = node;
  }
  const connections = doc.connections.filter((c) => !remove.has(c.sourceNode) && !remove.has(c.targetNode));
  return dropMembers({ ...doc, nodes, connections }, remove);
}

/** Moves nodes to absolute positions; unknown ids and unchanged positions are ignored. */
export function moveNodes(doc: FlowDocument, moves: NodeMove[]): FlowDocument | null {
  let changed = false;
  const nodes = { ...doc.nodes };
  for (const move of moves) {
    const node = nodes[move.id];
    if (!node) continue;
    if (node.position && node.position.x === move.position.x && node.position.y === move.position.y) continue;
    nodes[move.id] = { ...node, position: { x: move.position.x, y: move.position.y } };
    changed = true;
  }
  return changed ? fitGroups({ ...doc, nodes }, moves.map((m) => m.id)) : null;
}

/** Moves nodes by a delta (arrow keys). */
export function nudgeNodes(doc: FlowDocument, ids: string[], dx: number, dy: number): FlowDocument | null {
  if (dx === 0 && dy === 0) return null;
  const moves = ids
    .filter((id) => id in doc.nodes)
    .map((id) => ({ id, position: { x: doc.nodes[id].position.x + dx, y: doc.nodes[id].position.y + dy } }));
  return moveNodes(doc, moves);
}

/**
 * Applies a patch to one node and optionally drops connections in the same
 * step (wires on output ports a config change removed). An empty
 * description and the default order are not stored.
 */
export function updateNode(doc: FlowDocument, id: string, patch: NodePatch, options?: UpdateNodeOptions): FlowDocument | null {
  const node = doc.nodes[id];
  if (!node) return null;
  const next: FlowNode = { ...node, ...patch };
  if (!next.description) delete next.description;
  if (!next.processing) delete next.processing;
  const remove = new Set(options?.removeConnections || []);
  const connections = remove.size > 0 ? doc.connections.filter((c) => !remove.has(c.id)) : doc.connections;
  if (
    next.name === node.name &&
    next.disabled === node.disabled &&
    (next.description || '') === (node.description || '') &&
    (next.processing || '') === (node.processing || '') &&
    JSON.stringify(next.config) === JSON.stringify(node.config) &&
    connections === doc.connections
  ) {
    return null;
  }
  return { ...doc, nodes: { ...doc.nodes, [id]: next }, connections };
}

/** Connects two existing nodes unless the same connection already exists. */
export function addConnection(doc: FlowDocument, connection: Omit<NodeConnection, 'id'>, newId: IdGenerator = generateId): FlowDocument | null {
  if (!doc.nodes[connection.sourceNode] || !doc.nodes[connection.targetNode]) return null;
  if (doc.connections.some((existing) => isSameConnection(connection, existing))) return null;
  const next: NodeConnection = {
    id: newId(),
    sourceNode: connection.sourceNode,
    sourcePort: connection.sourcePort || 'output',
    targetNode: connection.targetNode,
    targetPort: connection.targetPort || 'input',
  };
  return { ...doc, connections: [...doc.connections, next] };
}

export function removeConnections(doc: FlowDocument, ids: string[]): FlowDocument | null {
  const remove = new Set(ids);
  const connections = doc.connections.filter((c) => !remove.has(c.id));
  return connections.length === doc.connections.length ? null : { ...doc, connections };
}

/** Replaces `edge` by two connections through `nodeId` (into `input`, out of `output`). */
function rewireThrough(connections: NodeConnection[], edge: NodeConnection, nodeId: string, newId: IdGenerator): NodeConnection[] {
  return [
    ...connections.filter((c) => c.id !== edge.id),
    { id: newId(), sourceNode: edge.sourceNode, sourcePort: edge.sourcePort, targetNode: nodeId, targetPort: 'input' },
    { id: newId(), sourceNode: nodeId, sourcePort: 'output', targetNode: edge.targetNode, targetPort: edge.targetPort },
  ];
}

/** Adds `node` in the middle of a connection, rewiring both ends. */
export function insertNodeOnEdge(doc: FlowDocument, node: FlowNode, connectionId: string, newId: IdGenerator = generateId): FlowDocument | null {
  const edge = doc.connections.find((c) => c.id === connectionId);
  if (!edge || node.id in doc.nodes) return null;
  return { ...doc, nodes: { ...doc.nodes, [node.id]: node }, connections: rewireThrough(doc.connections, edge, node.id, newId) };
}

/** Rewires a connection through an existing node that has no connections yet. */
export function spliceNodeIntoEdge(doc: FlowDocument, nodeId: string, connectionId: string, newId: IdGenerator = generateId): FlowDocument | null {
  const edge = doc.connections.find((c) => c.id === connectionId);
  if (!edge || !(nodeId in doc.nodes) || edge.sourceNode === nodeId || edge.targetNode === nodeId) return null;
  if (doc.connections.some((c) => c.sourceNode === nodeId || c.targetNode === nodeId)) return null;
  return { ...doc, connections: rewireThrough(doc.connections, edge, nodeId, newId) };
}

// Groups ------------------------------------------------------------------

/** Space between a group's frame and its members. */
export const GROUP_PADDING = 20;
/** Extra room above the members for the group's label. */
export const GROUP_LABEL_SPACE = 16;

/** The group each node or group belongs to. */
export function groupOwners(groups: Record<string, Group> | undefined): Map<string, string> {
  const owners = new Map<string, string>();
  for (const [id, group] of Object.entries(groups || {})) {
    for (const member of group.nodes) owners.set(member, id);
  }
  return owners;
}

/** The frame around nodes and groups, or null when there is none of them. */
function boundsOf(doc: FlowDocument, members: string[]): { x: number; y: number; w: number; h: number } | null {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const id of members) {
    const node = doc.nodes[id];
    const group = doc.groups?.[id];
    if (node) {
      minX = Math.min(minX, node.position.x);
      minY = Math.min(minY, node.position.y);
      maxX = Math.max(maxX, node.position.x + NODE_WIDTH);
      maxY = Math.max(maxY, node.position.y + NODE_HEIGHT);
    } else if (group) {
      minX = Math.min(minX, group.x);
      minY = Math.min(minY, group.y);
      maxX = Math.max(maxX, group.x + group.w);
      maxY = Math.max(maxY, group.y + group.h);
    }
  }
  if (minX === Infinity) return null;
  return {
    x: minX - GROUP_PADDING,
    y: minY - GROUP_PADDING - GROUP_LABEL_SPACE,
    w: maxX - minX + 2 * GROUP_PADDING,
    h: maxY - minY + 2 * GROUP_PADDING + GROUP_LABEL_SPACE,
  };
}

/** Recomputes the frames of the groups in `ids` and of the groups holding `ids`, innermost first, outwards. */
export function fitGroups(doc: FlowDocument, ids: string[]): FlowDocument {
  if (!doc.groups) return doc;
  const owners = groupOwners(doc.groups);
  const groups = { ...doc.groups };
  const visit = new Set<string>();
  for (const id of ids) {
    let owner = groups[id] ? id : owners.get(id);
    let guard = 0;
    while (owner && !visit.has(owner) && guard++ < 64) {
      visit.add(owner);
      owner = owners.get(owner);
    }
  }
  // Inner groups first: a group's depth is the length of its owner chain.
  const depth = (id: string) => {
    let d = 0;
    for (let owner = owners.get(id); owner && d < 64; owner = owners.get(owner)) d++;
    return d;
  };
  const next: FlowDocument = { ...doc, groups };
  for (const id of [...visit].sort((a, b) => depth(b) - depth(a))) {
    const bounds = boundsOf(next, groups[id].nodes);
    if (bounds) groups[id] = { ...groups[id], ...bounds };
  }
  return next;
}

/** Takes removed ids out of every group and drops groups left empty (repeatedly, for nesting). */
function dropMembers(doc: FlowDocument, removed: Set<string>): FlowDocument {
  if (!doc.groups) return doc;
  const gone = new Set(removed);
  const touched = new Set<string>();
  let groups = doc.groups;
  for (;;) {
    let changed = false;
    const next: Record<string, Group> = {};
    for (const [id, group] of Object.entries(groups)) {
      const members = group.nodes.filter((m) => !gone.has(m));
      if (members.length === 0) {
        gone.add(id);
        changed = true;
        continue;
      }
      if (members.length !== group.nodes.length) {
        changed = true;
        touched.add(id);
      }
      next[id] = members.length === group.nodes.length ? group : { ...group, nodes: members };
    }
    groups = next;
    if (!changed) break;
  }
  const remaining = Object.keys(groups).length > 0 ? groups : undefined;
  const result: FlowDocument = { ...doc, groups: remaining };
  if (!remaining) delete result.groups;
  return fitGroups(result, [...touched].filter((id) => !!remaining?.[id]));
}

/**
 * Takes out what refers to something that is not there: connections without
 * both nodes, members without a node or group, and all but one membership of
 * an item in several groups (that in the group which comes first in `prefer`).
 */
export function pruneDocument(doc: FlowDocument, prefer: string[] = []): FlowDocument {
  const connections = doc.connections.filter((c) => doc.nodes[c.sourceNode] && doc.nodes[c.targetNode]);
  const all = doc.groups || {};
  const taken = new Set<string>();
  const groups: Record<string, Group> = { ...all };
  for (const id of new Set([...prefer, ...Object.keys(all)])) {
    if (!all[id]) continue;
    groups[id] = { ...all[id], nodes: all[id].nodes.filter((m) => (doc.nodes[m] || all[m]) && !taken.has(m)) };
    groups[id].nodes.forEach((m) => taken.add(m));
  }
  return dropMembers({ ...doc, connections, groups }, new Set());
}

/**
 * Frames nodes (and groups) in a new group. Members keep their own group
 * only if every selected item shares it: then the new group nests inside
 * it; otherwise they leave it. Returns null for an empty selection.
 */
export function groupItems(doc: FlowDocument, ids: string[], groupId: string, name = ''): FlowDocument | null {
  const members = ids.filter((id) => id in doc.nodes || !!doc.groups?.[id]);
  if (members.length === 0 || doc.groups?.[groupId]) return null;
  const owners = groupOwners(doc.groups);
  const parents = new Set(members.map((id) => owners.get(id) || ''));
  const parent = parents.size === 1 ? [...parents][0] : '';
  const memberSet = new Set(members);
  const groups: Record<string, Group> = {};
  for (const [id, group] of Object.entries(doc.groups || {})) {
    const kept = group.nodes.filter((m) => !memberSet.has(m));
    groups[id] = { ...group, nodes: id === parent ? [...kept, groupId] : kept };
  }
  const bounds = boundsOf(doc, members)!;
  groups[groupId] = { id: groupId, name, nodes: members, ...bounds };
  const pruned = dropMembers({ ...doc, groups }, new Set());
  return fitGroups(pruned, [groupId]);
}

/** Removes a group; its members move to the group's own parent (if any). */
export function ungroup(doc: FlowDocument, groupId: string): FlowDocument | null {
  const target = doc.groups?.[groupId];
  if (!target) return null;
  const groups: Record<string, Group> = {};
  for (const [id, group] of Object.entries(doc.groups!)) {
    if (id === groupId) continue;
    const index = group.nodes.indexOf(groupId);
    groups[id] = index === -1 ? group : { ...group, nodes: [...group.nodes.slice(0, index), ...target.nodes, ...group.nodes.slice(index + 1)] };
  }
  const result: FlowDocument = { ...doc, groups: Object.keys(groups).length > 0 ? groups : undefined };
  if (!result.groups) delete result.groups;
  return result;
}

/** Every node inside a group, through nested groups. */
export function nodesInGroup(doc: FlowDocument, groupId: string): string[] {
  const out: string[] = [];
  const walk = (id: string, depth: number) => {
    const group = doc.groups?.[id];
    if (!group || depth > 64) return;
    for (const member of group.nodes) {
      if (doc.groups?.[member]) walk(member, depth + 1);
      else if (member in doc.nodes) out.push(member);
    }
  };
  walk(groupId, 0);
  return out;
}

/** Moves a group, everything in it and the frames of nested groups by a delta. */
export function moveGroup(doc: FlowDocument, groupId: string, dx: number, dy: number): FlowDocument | null {
  if (!doc.groups?.[groupId] || (dx === 0 && dy === 0)) return null;
  const nodes = { ...doc.nodes };
  for (const id of nodesInGroup(doc, groupId)) {
    nodes[id] = { ...nodes[id], position: { x: nodes[id].position.x + dx, y: nodes[id].position.y + dy } };
  }
  const groups = { ...doc.groups };
  const shift = (id: string, depth: number) => {
    const group = groups[id];
    if (!group || depth > 64) return;
    groups[id] = { ...group, x: group.x + dx, y: group.y + dy };
    for (const member of group.nodes) if (groups[member]) shift(member, depth + 1);
  };
  shift(groupId, 0);
  return fitGroups({ ...doc, nodes, groups }, [groupId]);
}

/** The group fields the group form changes. */
export type GroupPatch = Partial<Pick<Group, 'name' | 'env' | 'style'>>;

export function updateGroup(doc: FlowDocument, groupId: string, patch: GroupPatch): FlowDocument | null {
  const group = doc.groups?.[groupId];
  if (!group) return null;
  const next: Group = { ...group, ...patch };
  if (!next.env || (next.env as EnvVar[]).length === 0) delete next.env;
  if (JSON.stringify(next) === JSON.stringify(group)) return null;
  return { ...doc, groups: { ...doc.groups, [groupId]: next } };
}
