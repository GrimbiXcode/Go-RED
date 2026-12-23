import i18n from '../i18n';
import type { Dashboard, PointDefinition, ProjectContent } from '../types/generated';
import type { Flow } from '../types/flow';
import type { NodeMetadata } from '../types/node';
import { diffFlows, isEmptyDiff, type ChangeKind, type FlowDiff } from './flowDiff';
import { containerName } from './configNodes';
import { HOME_DASHBOARD } from './points';
import { subflowToFlow } from './subflows';

export interface VersionItem {
  kind: 'flow' | 'subflow';
  id: string;
  name: string;
  change: ChangeKind;
  before: Flow;
  after: Flow;
  diff: FlowDiff;
}

/** What an added or removed flow is compared with: only its content counts, not its settings. */
const emptied = (flow: Flow): Flow => ({ ...flow, nodes: {}, connections: [], groups: undefined });

/** The flows and subflows that differ between two versions. */
export function compareVersions(before: ProjectContent | null, after: ProjectContent, nodeTypes: NodeMetadata[]): VersionItem[] {
  const items: VersionItem[] = [];
  const compare = (kind: VersionItem['kind'], old: Flow[], now: Flow[]) => {
    const oldById = new Map(old.map((flow) => [flow.id, flow]));
    const nowById = new Map(now.map((flow) => [flow.id, flow]));
    for (const id of new Set([...nowById.keys(), ...oldById.keys()])) {
      const a = oldById.get(id);
      const b = nowById.get(id);
      const name = (b || a)!.name;
      const sides = { before: a || emptied(b!), after: b || emptied(a!) };
      const diff = diffFlows(sides.before, sides.after, nodeTypes);
      if (a && b && (a.order || 0) !== (b.order || 0)) diff.settings.push({ property: 'order', before: a.order, after: b.order });
      if (a && b && isEmptyDiff(diff)) continue;
      items.push({ kind, id, name, change: !a ? 'added' : !b ? 'removed' : 'changed', diff, ...sides });
    }
  };
  compare('flow', (before?.flows || []) as Flow[], (after.flows || []) as Flow[]);
  compare('subflow', (before?.subflows || []).map(subflowToFlow), (after.subflows || []).map(subflowToFlow));
  return items.sort((a, b) => a.name.localeCompare(b.name));
}

export interface DashboardChange {
  id: string;
  name: string;
  change: ChangeKind;
}

/** JSON with sorted keys and without empty fields, so only a real difference counts. */
const canonical = (value: unknown): string =>
  JSON.stringify(value, (_key, child: unknown) =>
    child && typeof child === 'object' && !Array.isArray(child)
      ? Object.fromEntries(
          Object.entries(child)
            .filter(([, v]) => v !== undefined && v !== null && v !== '' && v !== false)
            .sort(([a], [b]) => (a < b ? -1 : 1))
        )
      : child
  );

function differing<T>(before: T[], after: T[], key: (entry: T) => string, text: (entry: T) => string): { key: string; change: ChangeKind; entry: T }[] {
  const old = new Map(before.map((entry) => [key(entry), entry]));
  const now = new Map(after.map((entry) => [key(entry), entry]));
  return [...new Set([...now.keys(), ...old.keys()])].sort().flatMap((k) => {
    const a = old.get(k);
    const b = now.get(k);
    if (a && b && text(a) === text(b)) return [];
    return [{ key: k, change: !a ? ('added' as const) : !b ? ('removed' as const) : ('changed' as const), entry: (b ?? a)! }];
  });
}

/** The dashboards that differ between two versions; their revision is not part of a version. */
export const compareDashboards = (before: ProjectContent | null, after: ProjectContent): DashboardChange[] =>
  differing<Dashboard>(
    before?.dashboards ?? [],
    after.dashboards ?? [],
    (d) => d.id,
    ({ name, sections }) => canonical({ name, sections })
  ).map(({ key, change, entry }) => ({ id: key, name: entry.name, change }));

/** The paths of the data points whose settings differ between two versions. */
export const comparePoints = (before: ProjectContent | null, after: ProjectContent): string[] =>
  differing<PointDefinition>(before?.points ?? [], after.points ?? [], (p) => p.path, canonical).map(({ key }) => key);

/** The file of the data points in a version. */
export const POINTS_FILE = 'points/definitions.json';

/** Everything that differs between two versions. */
export interface Comparison {
  items: VersionItem[];
  dashboards: DashboardChange[];
  points: string[];
  empty: boolean;
}

export function compareContent(before: ProjectContent | null, after: ProjectContent, nodeTypes: NodeMetadata[]): Comparison {
  const items = compareVersions(before, after, nodeTypes);
  const dashboards = compareDashboards(before, after);
  const points = comparePoints(before, after);
  return { items, dashboards, points, empty: items.length + dashboards.length + points.length === 0 };
}

export const itemFile = (kind: 'flow' | 'subflow' | 'dashboard', id: string) => `${kind}s/${id}.json`;

export const dashboardTitle = (id: string, name: string) => i18n.t('versions.dashboard', { name: name || (id === HOME_DASHBOARD ? '' : id) }).trim();

/** The message of a version nobody describes: the names of what changed, without the skipped files. */
export function changedNames({ items, dashboards, points }: Comparison, skipped: ReadonlySet<string> = new Set()): string {
  return [
    ...items.filter((item) => !skipped.has(itemFile(item.kind, item.id))).map((item) => item.name || containerName(item)),
    ...dashboards.filter((d) => !skipped.has(itemFile('dashboard', d.id))).map((d) => dashboardTitle(d.id, d.name)),
    ...(points.length > 0 && !skipped.has(POINTS_FILE) ? [i18n.t('versions.points', { count: points.length })] : []),
  ]
    .join(', ')
    .slice(0, 200);
}
