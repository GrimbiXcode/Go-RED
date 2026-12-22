import i18n from '../i18n';
import type { EnvVar, Group, NodeMetadata, Property, Schema, Subflow } from '../types/generated';
import type { Flow, FlowNode, NodeConnection } from '../types/flow';

/**
 * Subflows in the editor (pure functions).
 *
 * A subflow is edited on the same canvas as a flow: `subflowToFlow` turns
 * it into a flow-shaped working copy in which the subflow's input is the
 * pseudo node `$in` and output k the pseudo node `$out:k`, and
 * `flowToSubflow` turns the working copy back. On the wire (and in the
 * engine) the input is the pseudo node id `$in` and the outputs are
 * connections to `$out` with `targetPort: "<k>"`.
 *
 * Instances are nodes of type `subflow:<id>`; `subflowNodeType` describes
 * them for the palette, the canvas and the edit tray like any node type.
 */

export const SUBFLOW_TYPE_PREFIX = 'subflow:';
export const SUBFLOW_CATEGORY = 'subflows';
export const SUBFLOW_IN_TYPE = 'subflow-in';
export const SUBFLOW_OUT_TYPE = 'subflow-out';
export const IN_NODE = '$in';
export const OUT_NODE = '$out';

/** Canvas id of the pseudo node for output k. */
export const outNodeId = (k: number) => `${OUT_NODE}:${k}`;

/** True for the pseudo nodes of a subflow working copy. */
export function isPseudoNode(id: string): boolean {
  return id === IN_NODE || id.startsWith(`${OUT_NODE}:`);
}

/** The subflow id an instance type refers to, or null. */
export function subflowIdOf(type: string): string | null {
  return type.startsWith(SUBFLOW_TYPE_PREFIX) && type.length > SUBFLOW_TYPE_PREFIX.length ? type.slice(SUBFLOW_TYPE_PREFIX.length) : null;
}

const prop = (type: string, label: string, extra: Partial<Property> = {}): Property => ({
  type,
  description: '',
  default: undefined,
  enum: [],
  pattern: '',
  label,
  ...extra,
});

/** The item schema of an environment variable list (name, type, value). */
export function envItemSchema(): Schema {
  const t = i18n.t.bind(i18n);
  return {
    properties: {
      name: prop('string', t('subflow.env.name'), { order: 1 }),
      type: prop('string', t('subflow.env.type'), {
        order: 2,
        default: 'str',
        widget: 'select',
        options: ['str', 'num', 'bool', 'json', 'env'].map((value) => ({ value, label: t(`subflow.env.types.${value}`) })),
      }),
      value: prop('string', t('subflow.env.value'), { order: 3 }),
    },
    required: ['name'],
  };
}

/** A list property of environment variables. */
export function envProperty(label: string, description = ''): Property {
  return prop('array', label, { description, widget: 'list', items: envItemSchema(), default: [] });
}

/** Node type metadata of the instances of a subflow. */
export function subflowNodeType(sf: Subflow): NodeMetadata {
  const t = i18n.t.bind(i18n);
  return {
    id: `${SUBFLOW_TYPE_PREFIX}${sf.id}`,
    type: `${SUBFLOW_TYPE_PREFIX}${sf.id}`,
    name: sf.name,
    description: sf.description || '',
    category: sf.category || SUBFLOW_CATEGORY,
    inputs: sf.inputs.length > 0 ? [{ id: 'input', name: t('subflow.input'), description: '', required: false }] : [],
    outputs: sf.outputs.map((port, k) => ({ id: String(k), name: port.label || String(k + 1), description: '', required: false })),
    configSchema: {
      properties: {
        env: envProperty(
          t('subflow.instanceEnv'),
          (sf.env || []).length > 0
            ? t('subflow.instanceEnvHelp', { names: (sf.env || []).map((v) => v.name).join(', ') })
            : t('subflow.instanceEnvNone')
        ),
      },
      required: [],
    },
    icon: sf.icon || 'boxes',
    tags: ['subflow'],
    color: sf.color || undefined,
    help: sf.description || undefined,
  };
}

/** Metadata of the pseudo nodes; they never show in the palette. */
export function pseudoNodeTypes(): NodeMetadata[] {
  const t = i18n.t.bind(i18n);
  const base = { description: '', category: SUBFLOW_CATEGORY, configSchema: { properties: {}, required: [] }, tags: [] as string[] };
  return [
    { ...base, id: SUBFLOW_IN_TYPE, type: SUBFLOW_IN_TYPE, name: t('subflow.input'), inputs: [], outputs: [{ id: 'output', name: '', description: '', required: false }], icon: 'log-in' },
    { ...base, id: SUBFLOW_OUT_TYPE, type: SUBFLOW_OUT_TYPE, name: t('subflow.output'), inputs: [{ id: 'input', name: '', description: '', required: false }], outputs: [], icon: 'log-out' },
  ];
}

/** True for types the palette leaves out. */
export function isHiddenType(type: string): boolean {
  return type === SUBFLOW_IN_TYPE || type === SUBFLOW_OUT_TYPE;
}

/**
 * The types that can be placed while `openSubflowId` is open (null in a
 * flow): no pseudo nodes, and no subflow that is the open one or places it,
 * directly or through others, because the server refuses such a loop.
 */
export function placeableTypes(types: NodeMetadata[], subflows: Subflow[], openSubflowId: string | null): NodeMetadata[] {
  const loops = new Set<string>(openSubflowId ? [openSubflowId] : []);
  for (let size = 0; size !== loops.size; ) {
    size = loops.size;
    for (const sf of subflows) if (Object.values(sf.nodes || {}).some((node) => loops.has(subflowIdOf(node.type) ?? ''))) loops.add(sf.id);
  }
  return types.filter((type) => !isHiddenType(type.type) && !loops.has(subflowIdOf(type.type) ?? ''));
}

/** Every node type the editor knows: the server's, the pseudo nodes and one per subflow. */
export function mergeNodeTypes(serverTypes: NodeMetadata[], subflows: Subflow[]): NodeMetadata[] {
  return [...serverTypes, ...pseudoNodeTypes(), ...subflows.map(subflowNodeType)];
}

/** The flow-shaped working copy of a subflow. */
export function subflowToFlow(sf: Subflow): Flow {
  const nodes: Record<string, FlowNode> = { ...sf.nodes };
  if (sf.inputs.length > 0) {
    nodes[IN_NODE] = { id: IN_NODE, type: SUBFLOW_IN_TYPE, name: '', position: { x: sf.inputs[0].x, y: sf.inputs[0].y }, config: {}, disabled: false };
  }
  sf.outputs.forEach((port, k) => {
    const id = outNodeId(k);
    nodes[id] = { id, type: SUBFLOW_OUT_TYPE, name: port.label || String(k + 1), position: { x: port.x, y: port.y }, config: {}, disabled: false };
  });
  const connections = sf.connections.map((c) => {
    const next = { ...c };
    if (c.sourceNode === IN_NODE) next.sourcePort = 'output';
    if (c.targetNode === OUT_NODE) {
      next.targetNode = outNodeId(Number(c.targetPort) || 0);
      next.targetPort = 'input';
    }
    return next;
  });
  return {
    id: sf.id,
    name: sf.name,
    description: sf.description || '',
    nodes,
    connections,
    groups: sf.groups,
    status: 'draft',
    config: { maxConcurrency: 0, environment: {} },
    createdAt: sf.createdAt || '',
    updatedAt: sf.updatedAt || '',
  };
}

/** Number of outputs in a working copy: the `$out:k` nodes, which are numbered without gaps. */
export function outputCount(nodes: Record<string, FlowNode>): number {
  let k = 0;
  while (outNodeId(k) in nodes) k++;
  return k;
}

/** Turns a working copy back into the subflow, on top of `base` (name, env, color, ...). */
export function flowToSubflow(flow: Pick<Flow, 'nodes' | 'connections' | 'groups'>, base: Subflow): Subflow {
  const nodes: Record<string, FlowNode> = {};
  for (const [id, node] of Object.entries(flow.nodes)) {
    if (!isPseudoNode(id)) nodes[id] = node;
  }
  const count = outputCount(flow.nodes);
  const input = flow.nodes[IN_NODE];
  const connections: NodeConnection[] = [];
  for (const c of flow.connections) {
    const next = { ...c };
    if (c.sourceNode === IN_NODE) {
      if (!input) continue;
      next.sourcePort = '';
    }
    if (c.targetNode.startsWith(`${OUT_NODE}:`)) {
      const k = Number(c.targetNode.slice(OUT_NODE.length + 1));
      if (!(k < count)) continue;
      next.targetNode = OUT_NODE;
      next.targetPort = String(k);
    }
    connections.push(next);
  }
  return {
    ...base,
    nodes,
    connections,
    groups: flow.groups,
    inputs: input ? [{ x: input.position.x, y: input.position.y }] : [],
    outputs: Array.from({ length: count }, (_, k) => {
      const node = flow.nodes[outNodeId(k)];
      return { x: node.position.x, y: node.position.y, label: base.outputs[k]?.label };
    }),
  };
}

/** What `planSubflowFromSelection` found. */
export interface SubflowPlan {
  /** The selected nodes, moved so the subflow starts near the origin. */
  nodes: Record<string, FlowNode>;
  /** Connections in wire form: inner ones, from `$in` and to `$out`. */
  connections: NodeConnection[];
  inputs: { x: number; y: number }[];
  outputs: { x: number; y: number }[];
  /** Where the instance goes: the selection's top-left corner. */
  position: { x: number; y: number };
  /** Connections from outside into the selection: they end at the instance's input. */
  incoming: NodeConnection[];
  /** Connections from the selection to outside, with the output index each now starts at. */
  outgoing: { connection: NodeConnection; output: number }[];
}

/**
 * Plans turning the selected nodes into a subflow: wires between them stay
 * inside; wires from outside become the subflow's single input; every
 * distinct (node, port) wired to the outside becomes an output. Returns
 * null for an empty selection or one containing pseudo nodes.
 */
export function planSubflowFromSelection(doc: Pick<Flow, 'nodes' | 'connections'>, ids: string[]): SubflowPlan | null {
  const selected = new Set(ids.filter((id) => id in doc.nodes));
  if (selected.size === 0 || [...selected].some(isPseudoNode)) return null;
  const xs = [...selected].map((id) => doc.nodes[id].position.x);
  const ys = [...selected].map((id) => doc.nodes[id].position.y);
  const minX = Math.min(...xs);
  const minY = Math.min(...ys);
  const maxX = Math.max(...xs);
  const offset = { x: 140 - minX, y: 40 - minY };

  const nodes: Record<string, FlowNode> = {};
  for (const id of selected) {
    const node = doc.nodes[id];
    nodes[id] = { ...node, position: { x: node.position.x + offset.x, y: node.position.y + offset.y } };
  }

  const connections: NodeConnection[] = [];
  const incoming: NodeConnection[] = [];
  const outgoing: { connection: NodeConnection; output: number }[] = [];
  const entryTargets = new Set<string>();
  const outputs = new Map<string, number>();
  for (const c of doc.connections) {
    const fromInside = selected.has(c.sourceNode);
    const toInside = selected.has(c.targetNode);
    if (fromInside && toInside) {
      connections.push(c);
    } else if (toInside) {
      incoming.push(c);
      entryTargets.add(c.targetNode);
    } else if (fromInside) {
      const key = `${c.sourceNode}\u0000${c.sourcePort || 'output'}`;
      if (!outputs.has(key)) {
        outputs.set(key, outputs.size);
        connections.push({ id: `${c.id}-out`, sourceNode: c.sourceNode, sourcePort: c.sourcePort, targetNode: OUT_NODE, targetPort: String(outputs.get(key)) });
      }
      outgoing.push({ connection: c, output: outputs.get(key)! });
    }
  }
  for (const target of entryTargets) {
    connections.push({ id: `in-${target}`, sourceNode: IN_NODE, sourcePort: '', targetNode: target, targetPort: 'input' });
  }

  const right = maxX + offset.x + 220;
  return {
    nodes,
    connections,
    inputs: entryTargets.size > 0 ? [{ x: 20, y: 40 }] : [],
    outputs: Array.from({ length: outputs.size }, (_, k) => ({ x: right, y: 40 + k * 60 })),
    position: { x: minX, y: minY },
    incoming,
    outgoing,
  };
}

/** Removes the planned nodes from `doc` and wires an instance (`instance`) in their place. */
export function replaceWithInstance<D extends Pick<Flow, 'nodes' | 'connections'> & { groups?: Record<string, Group> }>(
  doc: D,
  plan: SubflowPlan,
  instance: FlowNode,
  newId: () => string
): D {
  const nodes: Record<string, FlowNode> = {};
  for (const [id, node] of Object.entries(doc.nodes)) {
    if (!(id in plan.nodes)) nodes[id] = node;
  }
  nodes[instance.id] = instance;
  const connections = doc.connections.filter((c) => !(c.sourceNode in plan.nodes) && !(c.targetNode in plan.nodes));
  const seen = new Set<string>();
  for (const c of plan.incoming) {
    const key = `${c.sourceNode}\u0000${c.sourcePort}`;
    if (seen.has(key)) continue;
    seen.add(key);
    connections.push({ id: newId(), sourceNode: c.sourceNode, sourcePort: c.sourcePort, targetNode: instance.id, targetPort: 'input' });
  }
  for (const { connection, output } of plan.outgoing) {
    connections.push({ id: newId(), sourceNode: instance.id, sourcePort: String(output), targetNode: connection.targetNode, targetPort: connection.targetPort });
  }
  let groups = doc.groups;
  if (groups) {
    groups = Object.fromEntries(Object.entries(groups).map(([id, g]) => [id, { ...g, nodes: g.nodes.filter((m) => !(m in plan.nodes)) }]));
  }
  return { ...doc, nodes, connections, ...(groups ? { groups } : {}) };
}

/** Environment variables as the subflow and group forms edit them. */
export function envFromConfig(value: unknown): EnvVar[] {
  if (!Array.isArray(value)) return [];
  return value
    .filter((item): item is Record<string, unknown> => !!item && typeof item === 'object')
    .map((item) => ({ name: String(item.name ?? '').trim(), type: String(item.type || 'str'), value: String(item.value ?? '') }))
    .filter((v) => v.name !== '');
}
