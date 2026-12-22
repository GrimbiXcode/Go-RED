import { useEffect, useState } from 'react';
import type { PointHistory, PointKind, PointState } from '../types/generated';
import { fetchHistory } from './api';
import { useLiveStore } from './live';

/** What was kept of a point: loading it, and choosing how far to look back. */

const DAY = 24;
const RANGES = [DAY, 7 * DAY, 30 * DAY, 90 * DAY, 366 * DAY];
const MIN_REFRESH_MS = 30_000;

/** Whether a point has a history that can be drawn; texts, tables and images have none. */
const WITHOUT: PointKind[] = ['text', 'table', 'image'];
export const hasHistory = (point: PointState): boolean => !!point.definition.history && !WITHOUT.includes(point.kind) && !WITHOUT.includes(point.definition.kind);

/** The time ranges in hours that make sense for what is kept. */
export function rangesFor(point: PointState): number[] {
  const kept = (point.definition.history ?? 0) * DAY;
  return RANGES.filter((hours, index) => index === 0 || hours <= kept);
}

const rangeKey = (path: string) => `go-red.chart-range.${path}`;

/** The chosen range of a point. It belongs to this browser, not to the dashboard. */
export function useRange(point: PointState): [number, (hours: number) => void] {
  const { path } = point;
  const [hours, setHours] = useState(() => {
    try {
      return Number(window.localStorage.getItem(rangeKey(path)));
    } catch {
      return 0;
    }
  });
  const choose = (next: number) => {
    setHours(next);
    try {
      window.localStorage.setItem(rangeKey(path), String(next));
    } catch {
      // Then it lasts as long as the page.
    }
  };
  return [rangesFor(point).includes(hours) ? hours : DAY, choose];
}

/**
 * The history of a point, loaded again as time goes on; null before it is
 * there. `any` reads a point that the published dashboard may not show.
 */
export function useHistory(path: string, hours: number, buckets: number, any: boolean): { history: PointHistory | null; failed: boolean } {
  const id = useLiveStore((state) => state.dashboard?.id);
  const online = useLiveStore((state) => state.status === 'live');
  const [loaded, setLoaded] = useState<{ key: string; history: PointHistory | null; failed: boolean }>({ key: '', history: null, failed: false });
  const key = `${path}|${hours}`;
  useEffect(() => {
    if (!online || !id) return;
    let active = true;
    const load = () => {
      if (document.visibilityState === 'hidden') return;
      fetchHistory(any ? null : id, path, hours, buckets)
        .then((history) => active && setLoaded({ key, history, failed: false }))
        // What is shown stays until there is something newer.
        .catch(() => active && setLoaded((old) => (old.key === key && old.history ? old : { key, history: null, failed: true })));
    };
    load();
    const timer = setInterval(load, Math.max(MIN_REFRESH_MS, (hours * 3_600_000) / buckets));
    document.addEventListener('visibilitychange', load);
    return () => {
      active = false;
      clearInterval(timer);
      document.removeEventListener('visibilitychange', load);
    };
  }, [key, path, hours, buckets, any, id, online]);
  return loaded.key === key ? loaded : { history: null, failed: false };
}

/** The lowest and highest value of a history; null without any. */
export function extentOf(history: PointHistory): { low: number; high: number } | null {
  let low = Infinity;
  let high = -Infinity;
  for (const value of history.min) if (value !== null && value < low) low = value;
  for (const value of history.max) if (value !== null && value > high) high = value;
  return low <= high ? { low, high } : null;
}
