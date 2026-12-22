import type { DashboardTile, PointControl, PointState } from '../types/generated';

/**
 * What a tile may claim about its value:
 *   current  the value holds, `level` says how it stands to the limits
 *   stale    no value arrived in the expected time
 *   stopped  no running node writes the point any more
 *   empty    there is no value
 */
export type Condition = 'current' | 'stale' | 'stopped' | 'empty';

/** Whether a control only triggers something instead of asking for a value of the point. */
export const triggers = (control: PointControl): boolean => control.kind === 'button' || control.kind === 'form';

/** The points a tile shows. */
export const pointsOf = (tile: DashboardTile): string[] => (tile.custom ? tile.custom.points : [tile.point]);

/** Works out the condition of a point; `now` is the server's time in ms. */
export function conditionOf(point: PointState, now: number): Condition {
  if (point.value === null || point.value === undefined) {
    // Nothing is missing where no report is expected.
    const control = point.definition.control;
    return control && point.listening && (triggers(control) || control.noFeedback) ? 'current' : 'empty';
  }
  if (!point.active) return 'stopped';
  if (point.staleAfter > 0 && ageOf(point, now) > point.staleAfter * 1000) return 'stale';
  return 'current';
}

/** The age of the value in ms. */
export const ageOf = (point: PointState, now: number): number => (point.updatedAt ? Math.max(0, now - Date.parse(point.updatedAt)) : 0);

/** "3 min ago", in the largest unit that fits. */
export function formatAge(ms: number, language: string): string {
  const format = new Intl.RelativeTimeFormat(language, { numeric: 'always', style: 'short' });
  const seconds = Math.round(ms / 1000);
  if (seconds < 60) return format.format(-seconds, 'second');
  if (seconds < 3600) return format.format(-Math.floor(seconds / 60), 'minute');
  if (seconds < 48 * 3600) return format.format(-Math.floor(seconds / 3600), 'hour');
  return format.format(-Math.floor(seconds / 86400), 'day');
}

export interface Summary {
  /** Points beyond a limit, alarms first. */
  notices: PointState[];
  /** Points without a current value. */
  missing: PointState[];
  /** Buttons and forms that no flow listens to: they miss no value, but nothing happens. */
  blocked: PointState[];
}

/** What the headline of the dashboard says. */
export function summarize(points: PointState[], now: number): Summary {
  const current = points.filter((point) => conditionOf(point, now) === 'current');
  const rest = points.filter((point) => conditionOf(point, now) !== 'current');
  const isBlocked = ({ value, definition }: PointState) => !!definition.control && triggers(definition.control) && (value === null || value === undefined);
  return {
    notices: [...current.filter((p) => p.level === 'alarm'), ...current.filter((p) => p.level === 'warning')],
    missing: rest.filter((point) => !isBlocked(point)),
    blocked: rest.filter(isBlocked),
  };
}
