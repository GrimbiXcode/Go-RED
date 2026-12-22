import i18n from '../i18n';
import type { FlowSummary, NodeMetadata, ProjectConflict, ProjectContent, ProjectResolution } from '../types/generated';
import { errorMessage } from '../utils/errors';
import { dashboardTitle } from './versionDiff';

/** What the project mode (branches, merges, Git server) decides and shows, as pure functions. */

export type Resolutions = Record<string, ProjectResolution>;

/** Own words for what the server calls by a code, else its message. */
export function projectError(error: unknown): string {
  const code = (error as { code?: unknown } | null)?.code;
  const key = `project.errors.${String(code)}`;
  return typeof code === 'string' && i18n.exists(key) ? i18n.t(key, { detail: errorMessage(error), interpolation: { escapeValue: false } }) : errorMessage(error);
}

/** Whether a resolution takes the item away that one side removed. */
const removes = (conflict: ProjectConflict, resolution: ProjectResolution | undefined) => !!conflict.removed && resolution?.use === conflict.removed;

/** The names of the running flows that do not exist in a content; decided conflicts count. */
export function stoppedFlows(flows: FlowSummary[], content: Pick<ProjectContent, 'flows'>, conflicts: ProjectConflict[] = [], resolutions: Resolutions = {}): string[] {
  const kept = new Set((content.flows || []).map((flow) => flow.id));
  for (const conflict of conflicts) {
    if (conflict.kind !== 'flow' || conflict.itemId || !conflict.removed || !resolutions[conflict.key]) continue;
    if (removes(conflict, resolutions[conflict.key])) kept.delete(conflict.id);
    else kept.add(conflict.id);
  }
  return flows.filter((flow) => flow.status === 'running' && !kept.has(flow.id)).map((flow) => flow.name);
}

const OWN = ['type', 'name', 'description', 'disabled', 'config'];

const text = (...keys: string[]): string | undefined => {
  for (const key of keys) {
    const value: unknown = i18n.exists(key) ? i18n.t(key, { returnObjects: true }) : undefined;
    if (typeof value === 'string') return value;
  }
  return undefined;
};

/** The schema of the setting a conflict is about. */
export const conflictSchema = (conflict: ProjectConflict, nodeTypes: NodeMetadata[]) =>
  conflict.nodeType && conflict.property ? nodeTypes.find((type) => type.type === conflict.nodeType)?.configSchema?.properties?.[conflict.property.split('/')[0]] : undefined;

/** Where a conflict is, in the words of the editor: flow, node, setting. */
export function conflictPlace(conflict: ProjectConflict, nodeTypes: NodeMetadata[]): string[] {
  const { kind, id, name, itemKind, itemId, itemName, nodeType, property } = conflict;
  const container =
    kind === 'points'
      ? i18n.t('project.points')
      : kind === 'dashboard'
        ? dashboardTitle(id, name)
        : kind === 'subflow'
          ? i18n.t('search.inSubflow', { name: name || id })
          : name || id;
  const place = [container];
  if (itemKind || itemId) place.push(itemName || nodeTypes.find((type) => type.type === nodeType)?.name || nodeType || itemId || '');
  if (property) {
    // A setting inside a setting is a path: "rules/0/value".
    const [first, ...rest] = property.split('/');
    const label =
      conflictSchema(conflict, nodeTypes)?.label ||
      (kind === 'points' ? text(`point.${first}`) : undefined) ||
      (OWN.includes(first) ? text(`diff.property.${first}`) : text(`project.property.${first}`, `point.${first}`));
    place.push(label || first, ...rest.map((part) => (/^\d+$/.test(part) ? String(Number(part) + 1) : part)));
  }
  return place;
}

/** A value of a conflict as text, in the words of the edit tray where it has some. */
export function conflictValue(value: unknown, conflict: ProjectConflict, nodeTypes: NodeMetadata[]): string {
  if (value === undefined || value === null || value === '') return '';
  if (typeof value === 'boolean') return i18n.t(value ? 'diff.yes' : 'diff.no');
  const option = !conflict.property?.includes('/') && conflictSchema(conflict, nodeTypes)?.options?.find((entry) => entry.value === value);
  if (option && option.label) return option.label;
  return typeof value === 'string' ? value : JSON.stringify(value, null, 2);
}
