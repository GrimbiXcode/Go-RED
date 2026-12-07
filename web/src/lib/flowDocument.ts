import type { FlowNode, NodeConnection } from '../types/flow';
import { generateId } from '../utils/id';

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
}

export interface NodeMove {
  id: string;
  position: { x: number; y: number };
}

/** The node fields the edit tray and the selection commands change. */
export type NodePatch = Partial<Pick<FlowNode, 'name' | 'config' | 'disabled' | 'description'>>;

/** Side effects an edit may carry: connections that no longer have a port. */
export interface UpdateNodeOptions {
  removeConnections?: string[];
}

export type IdGenerator = () => string;

/** A new, enabled node with an empty config. */
export function createNode(id: string, type: string, position: { x: number; y: number }, name = ''): FlowNode {
  return { id, type, name, position, config: {}, disabled: false };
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
  return { nodes: { ...doc.nodes, [node.id]: node }, connections: doc.connections };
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
  return { doc: { nodes, connections: [...doc.connections, ...added] }, ids };
}

/** Removes nodes and every connection touching them. */
export function removeNodes(doc: FlowDocument, ids: string[]): FlowDocument | null {
  const remove = new Set(ids.filter((id) => id in doc.nodes));
  if (remove.size === 0) return null;
  const nodes: Record<string, FlowNode> = {};
  for (const [id, node] of Object.entries(doc.nodes)) {
    if (!remove.has(id)) nodes[id] = node;
  }
  const connections = doc.connections.filter((c) => !remove.has(c.sourceNode) && !remove.has(c.targetNode));
  return { nodes, connections };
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
  return changed ? { nodes, connections: doc.connections } : null;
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
 * description is not stored.
 */
export function updateNode(doc: FlowDocument, id: string, patch: NodePatch, options?: UpdateNodeOptions): FlowDocument | null {
  const node = doc.nodes[id];
  if (!node) return null;
  const next: FlowNode = { ...node, ...patch };
  if (!next.description) delete next.description;
  const remove = new Set(options?.removeConnections || []);
  const connections = remove.size > 0 ? doc.connections.filter((c) => !remove.has(c.id)) : doc.connections;
  if (
    next.name === node.name &&
    next.disabled === node.disabled &&
    (next.description || '') === (node.description || '') &&
    JSON.stringify(next.config) === JSON.stringify(node.config) &&
    connections === doc.connections
  ) {
    return null;
  }
  return { nodes: { ...doc.nodes, [id]: next }, connections };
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
  return { nodes: doc.nodes, connections: [...doc.connections, next] };
}

export function removeConnections(doc: FlowDocument, ids: string[]): FlowDocument | null {
  const remove = new Set(ids);
  const connections = doc.connections.filter((c) => !remove.has(c.id));
  return connections.length === doc.connections.length ? null : { nodes: doc.nodes, connections };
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
  return { nodes: { ...doc.nodes, [node.id]: node }, connections: rewireThrough(doc.connections, edge, node.id, newId) };
}

/** Rewires a connection through an existing node that has no connections yet. */
export function spliceNodeIntoEdge(doc: FlowDocument, nodeId: string, connectionId: string, newId: IdGenerator = generateId): FlowDocument | null {
  const edge = doc.connections.find((c) => c.id === connectionId);
  if (!edge || !(nodeId in doc.nodes) || edge.sourceNode === nodeId || edge.targetNode === nodeId) return null;
  if (doc.connections.some((c) => c.sourceNode === nodeId || c.targetNode === nodeId)) return null;
  return { nodes: doc.nodes, connections: rewireThrough(doc.connections, edge, nodeId, newId) };
}
