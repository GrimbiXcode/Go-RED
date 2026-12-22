import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../lib/points';
import type { PointState } from '../types/generated';
import { fetchImage } from './api';
import { useLiveStore } from './live';
import { Value } from './texts';

/** Values that are more than a line: a table and a picture. */

type Row = Record<string, unknown>;

const MAX_COLUMNS = 30;

/** The columns: those that are set, or else every property of the rows. */
export function columnsOf(point: PointState, rows: Row[]): { key: string; label: string }[] {
  const { columns } = point.definition;
  if (columns?.length) return columns.map((column) => ({ key: column.key, label: column.label || column.key }));
  return [...new Set(rows.flatMap((row) => Object.keys(row)))].slice(0, MAX_COLUMNS).map((key) => ({ key, label: key }));
}

export function TableView({ point }: { point: PointState }) {
  const { t, i18n } = useTranslation();
  const rows = point.value as Row[];
  const columns = useMemo(() => columnsOf(point, rows), [point, rows]);
  if (rows.length === 0) return <span className="db-value db-words">{t('dashboard.noRows')}</span>;
  const cell = (value: unknown) => {
    if (value === null || value === undefined) return '';
    if (typeof value === 'number') return formatNumber(value, i18n.language);
    if (typeof value === 'boolean') return value ? t('dashboard.yes') : t('dashboard.no');
    return typeof value === 'object' ? JSON.stringify(value) : String(value);
  };
  return (
    // It scrolls, so the keyboard has to reach it.
    <div className="db-table" role="region" aria-label={point.name} tabIndex={0} data-testid="tile-table">
      <table>
        <thead>
          <tr>
            {columns.map((column) => (
              <th key={column.key} scope="col">
                {column.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, index) => (
            <tr key={index}>
              {columns.map(({ key }) => (
                <td key={key} data-number={typeof row[key] === 'number' || undefined}>
                  {cell(row[key])}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** The picture of a point. While a new one loads, the one before stays. */
export function ImageView({ point, any }: { point: PointState; any: boolean }) {
  const { t } = useTranslation();
  const dashboardId = useLiveStore((state) => state.dashboard?.id);
  const [url, setUrl] = useState('');
  const [failed, setFailed] = useState(false);
  const wanted = useRef(point.value);
  wanted.current = point.value;
  const busy = useRef(false);
  const alive = useRef(false);
  const { path, value } = point;

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  useEffect(() => {
    // One at a time: a camera may be faster than the network, and then every
    // picture that was given up for the next one would never be seen.
    if (busy.current || dashboardId === undefined) return;
    busy.current = true;
    void (async () => {
      let loaded: unknown;
      while (alive.current && loaded !== wanted.current) {
        loaded = wanted.current;
        try {
          const next = URL.createObjectURL(await fetchImage(any ? null : dashboardId, path));
          if (alive.current) {
            setUrl(next);
            setFailed(false);
          } else URL.revokeObjectURL(next);
        } catch {
          if (alive.current) setFailed(true);
        }
      }
      busy.current = false;
    })();
  }, [value, path, any, dashboardId]);
  useEffect(() => () => URL.revokeObjectURL(url), [url]);

  if (failed) return <span className="db-status">{t('dashboard.imageFailed')}</span>;
  return url ? <img className="db-image" src={url} alt={point.name} data-testid="tile-image" /> : <span className="db-status">{t('dashboard.imageLoading')}</span>;
}

/** The value of a point in the way of its kind; `short` for a tile without room. */
export function Content({ point, any = false, short = false }: { point: PointState; any?: boolean; short?: boolean }) {
  if (point.kind === 'table' && Array.isArray(point.value) && !short) return <TableView point={point} />;
  if (point.kind === 'image' && typeof point.value === 'string') return <ImageView key={point.path} point={point} any={any} />;
  return <Value point={point} />;
}
