import type { DashboardTile, PointRange, PointState, TileView } from '../types/generated';
import { triggers } from './condition';

/** The scale of a number: its range, or else that of its slider. */
export function scaleOf(point: PointState): PointRange | null {
  const { range, control } = point.definition;
  if (range) return range;
  if (control?.kind !== 'slider') return null;
  const scale = { min: control.min ?? 0, max: control.max ?? 0 };
  return scale.min < scale.max ? scale : null;
}

/** The views that fit a point; '' is its control, or else its value. */
export function viewsFor(point: PointState): TileView[] {
  const views: TileView[] = [''];
  const { control } = point.definition;
  // A button or form without feedback never has a value.
  if (control && !(control.noFeedback && triggers(control))) views.push('value');
  if ((point.kind === 'number' || point.definition.kind === 'number') && scaleOf(point)) views.push('bar');
  return views;
}

/** The view a tile gets: what does not fit its point is shown like ''. */
export const viewOf = (tile: DashboardTile, point: PointState): TileView => (tile.view && viewsFor(point).includes(tile.view) ? tile.view : '');
