import { lazy, Suspense } from 'react';
import { useTranslation } from 'react-i18next';
import type { PointHistory, PointState } from '../types/generated';
import { formatNumber } from '../lib/points';
import { extentOf, rangesFor, useHistory, useRange } from './historyData';
import { usePointTexts } from './texts';

// The chart library is loaded by the first chart, not with the page.
const Chart = lazy(() => import('./Chart'));

interface HistoryProps {
  point: PointState;
  /** While editing: the point may not be on the published dashboard. */
  any?: boolean;
}

/** How a number went in the last 24 hours, without axes: next to the value. */
export function Spark({ point, any = false }: HistoryProps) {
  const { history } = useHistory(point.path, 24, 60, any);
  const extent = history && extentOf(history);
  if (!history || !extent) return null;
  // A value that hardly moves is a flat line in the middle.
  const pad = Math.max((extent.high - extent.low) * 0.05, Math.abs(extent.high) * 0.002, 1e-9);
  const low = extent.low - pad;
  const x = (t: number) => (((t - history.from) / (history.to - history.from)) * 100).toFixed(2);
  const y = (value: number) => (40 - ((value - low) / (extent.high + pad - low)) * 40).toFixed(2);
  const runs: number[][] = [[]];
  history.mean.forEach((value, index) => (value === null ? runs.push([]) : runs[runs.length - 1].push(index)));
  const line = (run: number[], of: (number | null)[]) => run.map((index) => `${x(history.times[index])} ${y(of[index]!)}`).join('L');
  const drawn = runs.filter((run) => run.length > 1);
  return (
    <svg className="db-spark" viewBox="0 0 100 40" preserveAspectRatio="none" aria-hidden="true" data-testid="spark">
      <path className="db-spark-range" d={drawn.map((run) => `M${line(run, history.max)}L${line([...run].reverse(), history.min)}Z`).join('')} />
      <path className="db-spark-line" d={drawn.map((run) => `M${line(run, history.mean)}`).join('')} />
    </svg>
  );
}

/** When a boolean was on, as a band over the time. */
function Band({ point, history, hours }: { point: PointState; history: PointHistory; hours: number }) {
  const { t } = useTranslation();
  const { value, language } = usePointTexts();
  const { from, to, spans, onMs } = history;
  const share = (ms: number) => `${(ms / (to - from)) * 100}%`;
  const time = (at: number) => new Date(at).toLocaleString(language, hours <= 24 ? { hour: '2-digit', minute: '2-digit' } : { day: 'numeric', month: 'numeric', hour: '2-digit', minute: '2-digit' });
  const label = new Date(from + 1).toLocaleString(language, hours <= 24 ? { hour: '2-digit', minute: '2-digit' } : { day: 'numeric', month: 'numeric' });
  const minutes = onMs / 60_000;
  const duration = minutes < 1 ? t('dashboard.history.underMinute') : minutes < 60 ? t('dashboard.history.minutes', { count: Math.round(minutes) }) : t('dashboard.history.hours', { value: formatNumber(minutes / 60, language, 1) });
  const total = t('dashboard.history.onFor', { duration, value: value(point, true), range: rangeText(t, hours) });
  return (
    <div className="db-history" data-testid="band">
      <p>{total}</p>
      <div className="db-band" role="img" aria-label={total}>
        {spans.map((span) => (
          <i key={span.from} data-on={span.on || undefined} style={{ left: share(span.from - from), width: share(span.to - span.from) }} title={`${value(point, span.on)}: ${time(span.from)} – ${time(span.to)}`} />
        ))}
      </div>
      <div className="db-band-axis" aria-hidden="true">
        <span>{label}</span>
        <span>{t('dashboard.history.now')}</span>
      </div>
    </div>
  );
}

type Translate = ReturnType<typeof useTranslation>['t'];
const rangeText = (t: Translate, hours: number) => (hours <= 24 ? t('dashboard.history.day') : t('dashboard.history.days', { count: hours / 24 }));

/** The history of a point in full: a chart or a band, and how far it looks back. */
export function HistoryView({ point, any = false, tone }: HistoryProps & { tone?: string }) {
  const { t } = useTranslation();
  const [hours, setHours] = useRange(point);
  const { history, failed } = useHistory(point.path, hours, 300, any);
  const ranges = rangesFor(point);
  const empty = history && (point.kind === 'boolean' ? history.spans.length === 0 : !extentOf(history));
  return (
    <div className="db-past" data-testid="history">
      {failed || empty ? (
        <p className="db-plot db-plot-empty">{t(failed ? 'dashboard.history.failed' : 'dashboard.history.empty')}</p>
      ) : !history ? (
        <div className={point.kind === 'boolean' ? undefined : 'db-plot'} />
      ) : point.kind === 'boolean' ? (
        <Band point={point} history={history} hours={hours} />
      ) : (
        <Suspense fallback={<div className="db-plot" />}>
          <Chart point={point} history={history} hours={hours} tone={tone} range={rangeText(t, hours)} />
        </Suspense>
      )}
      {ranges.length > 1 && (
        <div className="db-ranges" role="group" aria-label={t('dashboard.history.range')}>
          {ranges.map((range) => (
            <button key={range} type="button" aria-pressed={range === hours} onClick={() => setHours(range)}>
              {rangeText(t, range)}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
