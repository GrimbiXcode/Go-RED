import type { NodeConnection } from '../types/flow';
import type { Group } from '../types/generated';
import { isSameConnection, pruneDocument, type FlowDocument } from './flowDocument';
import { same } from './flowDiff';

/**
 * Repeats in one version of a document what changed between two others.
 *
 * When the editor takes over what somebody else changed, its undo history
 * holds documents without those changes: undoing would take them back.
 * `rebaseDocument` brings them into every one of these documents.
 */

type Fields = Record<string, unknown>;

/** Repeats the changed fields; `parts` are fields with an own way to do it. */
function rebaseFields(target: Fields, before: Fields, after: Fields, parts: Record<string, (target: unknown, before: unknown, after: unknown) => unknown> = {}): Fields {
  const next = { ...target };
  for (const key of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (same(before[key], after[key])) continue;
    if (parts[key]) next[key] = parts[key](target[key], before[key], after[key]);
    else if (after[key] === undefined) delete next[key];
    else next[key] = after[key];
  }
  return next;
}

function rebaseItems<T extends object>(target: Record<string, T>, before: Record<string, T>, after: Record<string, T>, parts: Parameters<typeof rebaseFields>[3]): Record<string, T> {
  const next = { ...target };
  for (const id of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (!after[id]) delete next[id];
    else if (!before[id]) next[id] = after[id];
    else if (next[id] && !same(before[id], after[id])) next[id] = rebaseFields(next[id] as Fields, before[id] as Fields, after[id] as Fields, parts) as T;
  }
  return next;
}

const config = (target: unknown, before: unknown, after: unknown) => rebaseFields((target ?? {}) as Fields, (before ?? {}) as Fields, (after ?? {}) as Fields);

const members = (target: unknown, before: unknown, after: unknown) => {
  const [was, is] = [before as string[], after as string[]];
  const kept = (target as string[]).filter((id) => !was.includes(id) || is.includes(id));
  return [...kept, ...is.filter((id) => !was.includes(id) && !kept.includes(id))];
};

const without = (list: NodeConnection[], other: NodeConnection[]) => list.filter((wire) => !other.some((entry) => isSameConnection(wire, entry)));

export function rebaseDocument(doc: FlowDocument, before: FlowDocument, after: FlowDocument): FlowDocument {
  const nodes = rebaseItems(doc.nodes, before.nodes, after.nodes, { config });
  const kept = without(doc.connections, without(before.connections, after.connections));
  const connections = [...kept, ...without(without(after.connections, before.connections), kept)];
  const groups = rebaseItems<Group>(doc.groups ?? {}, before.groups ?? {}, after.groups ?? {}, { nodes: members });
  return pruneDocument({ nodes, connections, groups }, Object.keys(after.groups ?? {}));
}
