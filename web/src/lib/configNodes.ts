import type { FlowNode } from '../types/flow';
import type { NodeMetadata } from '../types/node';

function strings(value: unknown, out: Set<string>): void {
  if (typeof value === 'string') out.add(value);
  else if (Array.isArray(value)) value.forEach((item) => strings(item, out));
  else if (value && typeof value === 'object') Object.values(value).forEach((item) => strings(item, out));
}

/** The node ids plus the config nodes they refer to, directly or through another config node. */
export function withConfigNodes(nodes: Record<string, FlowNode>, ids: string[], nodeTypes: NodeMetadata[]): string[] {
  const configTypes = new Set(nodeTypes.filter((type) => type.category === 'config').map((type) => type.type));
  const result = new Set(ids);
  const queue = [...ids];
  for (let id = queue.pop(); id !== undefined; id = queue.pop()) {
    const refs = new Set<string>();
    strings(nodes[id]?.config, refs);
    for (const ref of refs) {
      if (result.has(ref) || !nodes[ref] || !configTypes.has(nodes[ref].type)) continue;
      result.add(ref);
      queue.push(ref);
    }
  }
  return [...result];
}
