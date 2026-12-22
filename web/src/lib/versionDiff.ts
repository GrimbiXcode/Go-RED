import type { Dashboard, PointDefinition, ProjectContent } from '../types/generated';
import type { ChangeKind } from './flowDiff';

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
