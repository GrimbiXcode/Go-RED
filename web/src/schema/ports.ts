import type { NodeMetadata, Port, Schema } from '../types/generated';
import type { NodeConnection } from '../types/flow';
import { optionsOf } from './properties';

function getPath(value: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((current, segment) => {
    if (current === null || current === undefined || typeof current !== 'object') return undefined;
    return (current as Record<string, unknown>)[segment];
  }, value);
}

/**
 * Renders an output label template ("{{operator}} {{value.value}}") for one
 * list element. A placeholder that names a select property of the item
 * schema shows the option's label. Blank results fall back to the index.
 */
export function renderPortLabel(template: string | undefined, item: unknown, index: number, itemSchema?: Schema | null): string {
  const fallback = String(index + 1);
  if (!template) return fallback;
  const text = template
    .replace(/\{\{\s*([\w.]+)\s*\}\}/g, (_match, path: string) => {
      const raw = getPath(item, path);
      if (raw === undefined || raw === null) return '';
      const prop = itemSchema?.properties?.[path];
      if (prop) {
        const option = optionsOf(prop).find((o) => o.value === String(raw));
        if (option) return option.label;
      }
      return typeof raw === 'object' ? JSON.stringify(raw) : String(raw);
    })
    .replace(/\s+/g, ' ')
    .trim();
  return text || fallback;
}

/**
 * Output ports of a node: fixed from the metadata, or derived from the
 * outputsFrom property, one per array element (at least `min`) or as many
 * as a number says (`min` while it is missing). Mirrors
 * registry.OutputPortIDs.
 */
export function outputPortsFor(metadata: NodeMetadata | null | undefined, config: Record<string, unknown> | undefined): Port[] {
  if (!metadata) return [];
  const from = metadata.outputsFrom;
  if (!from) return metadata.outputs || [];
  const raw = config?.[from.property];
  const items = Array.isArray(raw) ? raw : [];
  const count =
    typeof raw === 'number' && Number.isFinite(raw) ? Math.max(Math.trunc(raw), 0) : Math.max(items.length, from.min || 0);
  const itemSchema = metadata.configSchema?.properties?.[from.property]?.items;
  return Array.from({ length: count }, (_, index) => ({
    id: String(index),
    name: renderPortLabel(from.label, items[index], index, itemSchema),
    description: '',
    required: false,
  }));
}

/** IDs of the output handles the canvas draws for a node (the default "output" when a type declares no ports). */
export function outputPortIds(metadata: NodeMetadata | null | undefined, config: Record<string, unknown> | undefined): string[] {
  if (!metadata) return [];
  const outputs = outputPortsFor(metadata, config);
  const noPortsDefined = (metadata.inputs || []).length === 0 && outputs.length === 0 && !metadata.outputsFrom;
  return noPortsDefined ? ['output'] : outputs.map((port) => port.id);
}

/**
 * Whether a node's type is one the server lacks. Subflow instances are not
 * meant: their types come from the subflow list.
 */
export function isMissingType(type: string, metadata: NodeMetadata | null | undefined, typesLoaded: boolean): boolean {
  return typesLoaded && !metadata && !type.startsWith('subflow:');
}

/**
 * Stand-in metadata for a node whose type the server does not have (a
 * Node-RED contrib node from an import): one input, and an output for every
 * port its connections use, at least one.
 */
export function missingNodeType(node: { id: string; type: string }, connections: NodeConnection[]): NodeMetadata {
  const port = (id: string): Port => ({ id, name: '', description: '', required: false });
  const numbers = connections.filter((c) => c.sourceNode === node.id && /^\d{1,3}$/.test(c.sourcePort || '')).map((c) => Number(c.sourcePort));
  const count = Math.max(1, ...numbers.map((n) => n + 1));
  return {
    id: node.type,
    type: node.type,
    name: node.type,
    description: '',
    category: 'custom',
    inputs: [port('input')],
    outputs: Array.from({ length: count }, (_, index) => ({ ...port(index === 0 ? 'output' : String(index)), name: count > 1 ? String(index + 1) : '' })),
    configSchema: { properties: {}, required: [] },
    icon: '',
    tags: [],
  };
}

/** Connections leaving a node from a port it no longer has. */
export function connectionsOnMissingPorts(connections: NodeConnection[], nodeId: string, portIds: string[]): NodeConnection[] {
  const known = new Set(portIds);
  return connections.filter((c) => c.sourceNode === nodeId && !known.has(c.sourcePort || 'output'));
}
