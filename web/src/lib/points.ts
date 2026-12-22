/** Data points and dashboards, as the editor and the dashboard page need them. */
import type { PointState } from '../types/generated';

/** The dashboard every server has. */
export const HOME_DASHBOARD = 'home';
export const DASHBOARD_URL = `/d/${HOME_DASHBOARD}`;

/** One part of a point path: lower case, with dashes for what the server refuses. */
function segment(text: string, fallback: string): string {
  const clean = text
    .normalize('NFC')
    .toLowerCase()
    .replace(/[^\p{L}\p{M}\p{N}]+/gu, '-')
    .replace(/^[-\p{M}]+|-+$/gu, '')
    .slice(0, 60)
    .replace(/-+$/, '');
  return clean || fallback;
}

/** A path for what a node of a flow puts out, numbered when it is taken. */
export function freePointPath(flowName: string, nodeName: string, taken: ReadonlySet<string>): string {
  const base = `${segment(flowName, 'flow')}/${segment(nodeName, 'value')}`;
  let path = base;
  for (let n = 2; taken.has(path); n++) path = `${base}-${n}`;
  return path;
}

/** A number the way the language writes it, with a real minus sign. */
export function formatNumber(value: number, language: string, decimals?: number): string {
  const digits = decimals ?? (Math.abs(value) >= 1 || value === 0 ? 2 : 4);
  return new Intl.NumberFormat(language, { minimumFractionDigits: decimals ?? 0, maximumFractionDigits: digits }).format(value).replace('-', '\u2212');
}

export interface OnOff {
  on: string;
  off: string;
  image: string;
  rows: (count: number) => string;
}

/** The value of a point without its unit; null when it has none. */
export function formatValue(point: PointState, language: string, words: OnOff): string | null {
  const { value, definition } = point;
  if (Array.isArray(value)) return words.rows(value.length);
  // The value of an image is only its ID.
  if (point.kind === 'image' && typeof value === 'string') return words.image;
  if (typeof value === 'number') return formatNumber(value, language, definition.decimals);
  if (typeof value === 'boolean') return value ? definition.trueText || words.on : definition.falseText || words.off;
  return typeof value === 'string' ? value : null;
}

/** The unit to show: only numbers have one. */
export const unitOf = (point: PointState): string => (typeof point.value === 'number' ? point.definition.unit || '' : '');
