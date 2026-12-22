import { useEffect, useRef, useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import uPlot from 'uplot';
import 'uplot/dist/uPlot.min.css';
import type { PointHistory, PointState } from '../types/generated';
import { extentOf } from './historyData';
import { usePointTexts } from './texts';

const HEIGHT = 200;

/** From where to where the chart goes: the values, and a limit that is close to them. */
export function domainOf(point: PointState, low: number, high: number): [number, number] {
  const room = Math.max((high - low) * 1.5, Math.abs(high) * 0.02, 1e-6);
  const near = Object.values(point.definition.limits).filter((limit): limit is number => typeof limit === 'number' && limit > low - room && limit < high + room);
  const from = Math.min(low, ...near);
  const to = Math.max(high, ...near);
  const pad = Math.max((to - from) * 0.08, Math.abs(to) * 0.002, 1e-6);
  return [from - pad, to + pad];
}

const dataOf = (history: PointHistory): uPlot.AlignedData => [history.times.map((t) => t / 1000), history.max, history.min, history.mean];

/**
 * A number over time: its mean as a line and what it reached as a shade
 * around it, in the colour of the text. A gap stays a gap.
 */
export default function Chart({ point, history, hours, tone, range }: { point: PointState; history: PointHistory; hours: number; tone?: string; range: string }) {
  const { t } = useTranslation();
  const { full, limit, language } = usePointTexts();
  const box = useRef<HTMLDivElement>(null);
  const plot = useRef<uPlot | null>(null);
  const [at, setAt] = useState<{ index: number; share: number } | null>(null);
  // uPlot calls back later, with what is current then.
  const latest = useRef({ point, history, limit });
  latest.current = { point, history, limit };

  useEffect(() => {
    const element = box.current!;
    const ink = () => getComputedStyle(element).color;
    const font = `13px ${getComputedStyle(element).fontFamily}`;
    const shade = (part: number) => () => `color-mix(in srgb, ${ink()} ${part}%, transparent)`;
    const day = new Intl.DateTimeFormat(language, hours <= 24 ? { hour: '2-digit', minute: '2-digit' } : { day: 'numeric', month: 'numeric' });
    const axis = { font, stroke: shade(75), ticks: { show: false } };
    const chart = new uPlot(
      {
        width: Math.max(element.clientWidth, 100),
        height: HEIGHT,
        legend: { show: false },
        // The last time is centred on the edge: half of it needs room.
        padding: [8, 4 + 3.5 * day.format(0).length, 0, 0],
        cursor: { y: false, drag: { x: false, y: false }, points: { size: 9 } },
        scales: {
          x: { range: () => [latest.current.history.from / 1000, latest.current.history.to / 1000] },
          y: {
            range: () => {
              const { low, high } = extentOf(latest.current.history) ?? { low: 0, high: 1 };
              return domainOf(latest.current.point, low, high);
            },
          },
        },
        axes: [
          { ...axis, grid: { show: false }, size: 26, space: 64, values: (_u, times) => times.map((time) => day.format(time * 1000)) },
          { ...axis, grid: { stroke: shade(14), width: 1 }, space: 40, size: (_u, values) => 14 + 8 * Math.max(2, ...(values ?? []).map((value) => value.length)), values: (_u, values) => values.map((value) => new Intl.NumberFormat(language, { maximumFractionDigits: 6 }).format(value)) },
        ],
        series: [{}, { points: { show: false }, width: 0 }, { points: { show: false }, width: 0 }, { stroke: ink, width: 2, points: { show: false } }],
        bands: [{ series: [1, 2], fill: shade(18) }],
        hooks: {
          draw: [
            (u) => {
              const { ctx, bbox } = u;
              ctx.save();
              ctx.strokeStyle = ctx.fillStyle = shade(65)();
              ctx.textAlign = 'left'; // the axes leave it at the right
              ctx.textBaseline = 'alphabetic';
              ctx.lineWidth = 1.5 * uPlot.pxRatio;
              ctx.font = `${12 * uPlot.pxRatio}px ${getComputedStyle(element).fontFamily}`;
              const { min, max } = u.scales.y;
              for (const value of Object.values(latest.current.point.definition.limits)) {
                if (typeof value !== 'number' || value < min! || value > max!) continue;
                const y = u.valToPos(value, 'y', true);
                ctx.setLineDash([6 * uPlot.pxRatio, 4 * uPlot.pxRatio]);
                ctx.beginPath();
                ctx.moveTo(bbox.left, y);
                ctx.lineTo(bbox.left + bbox.width, y);
                ctx.stroke();
                ctx.fillText(latest.current.limit(latest.current.point, value), bbox.left + 4 * uPlot.pxRatio, y - 5 * uPlot.pxRatio);
              }
              ctx.restore();
            },
          ],
          setCursor: [
            (u) => {
              const index = u.cursor.idx;
              const known = typeof index === 'number' && u.cursor.left! >= 0 && latest.current.history.mean[index] !== null;
              setAt(known ? { index, share: (100 * (u.valToPos(u.data[0][index], 'x') + u.bbox.left / uPlot.pxRatio)) / u.width } : null);
            },
          ],
        },
      },
      dataOf(latest.current.history),
      element
    );
    plot.current = chart;
    const observer = new ResizeObserver(() => element.clientWidth > 0 && element.clientWidth !== chart.width && chart.setSize({ width: element.clientWidth, height: HEIGHT }));
    observer.observe(element);
    // Light and dark change the colours, which a canvas does not notice.
    const redraw = () => chart.redraw(false);
    const theme = new MutationObserver(redraw);
    theme.observe(document.documentElement, { attributes: true });
    const scheme = window.matchMedia('(prefers-color-scheme: dark)');
    scheme.addEventListener('change', redraw);
    return () => {
      observer.disconnect();
      theme.disconnect();
      scheme.removeEventListener('change', redraw);
      chart.destroy();
      plot.current = null;
    };
  }, [language, hours]);

  useEffect(() => {
    plot.current?.setData(dataOf(history));
  }, [history]);
  const { limits } = point.definition;
  useEffect(() => {
    plot.current?.redraw(true, true);
  }, [tone, limits]);

  const onKey = (event: KeyboardEvent) => {
    const by = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    const chart = plot.current;
    if (!by || !chart) return;
    event.preventDefault();
    const { times, mean } = history;
    let index = at ? at.index + by : times.length - 1;
    while (mean[index] === null) index += by;
    if (index >= 0 && index < times.length) chart.setCursor({ left: chart.valToPos(times[index] / 1000, 'x'), top: 0 });
  };

  const extent = extentOf(history)!;
  const summary = t('dashboard.history.summary', { name: point.name, range, low: full(point, extent.low), high: full(point, extent.high) });
  let shown = '';
  if (at && at.index < history.times.length && history.mean[at.index] !== null) {
    const [low, high] = [history.min[at.index]!, history.max[at.index]!];
    const value = full(point, low) === full(point, high) ? full(point, high) : `${full(point, low)} – ${full(point, high)}`;
    shown = `${value}, ${new Date(history.times[at.index]).toLocaleString(language, hours <= 24 ? { hour: '2-digit', minute: '2-digit' } : { day: 'numeric', month: 'numeric', hour: '2-digit', minute: '2-digit' })}`;
  }
  return (
    <div className="db-plot" role="application" tabIndex={0} aria-label={summary} onKeyDown={onKey} onBlur={() => plot.current?.setCursor({ left: -10, top: -10 })} data-testid="chart">
      <div ref={box} />
      <output className="db-tip" hidden={!shown} style={at ? { left: `${at.share}%`, transform: `translateX(-${at.share}%)` } : undefined}>
        {shown}
      </output>
    </div>
  );
}
