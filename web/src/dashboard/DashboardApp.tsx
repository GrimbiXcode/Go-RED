import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Clock, OctagonAlert, TriangleAlert, Unplug } from 'lucide-react';
import { TokenPrompt } from '../components/TokenPrompt';
import { DASHBOARD_URL, formatNumber, formatValue, unitOf } from '../lib/points';
import type { DashboardTile, PointState } from '../types/generated';
import { ageOf, conditionOf, formatAge, summarize } from './condition';
import { connectDashboard, removeTile, useLiveStore } from './live';

const tileElementId = (tileId: string) => `tile-${tileId}`;

/** The server's time, renewed every second so ages move on without a message. */
function useServerTime(): number {
  const offset = useLiveStore((state) => state.clockOffset);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  // A message may have come after the last tick.
  return Math.max(now, Date.now()) + offset;
}

/** The texts of a point: its value, and what there is to say about it. */
function usePointTexts() {
  const { t, i18n } = useTranslation();
  const language = i18n.language;
  const value = (point: PointState) => formatValue(point, language, { on: t('dashboard.on'), off: t('dashboard.off') });
  const limit = (point: PointState, number: number) => [formatNumber(number, language, point.definition.decimals), point.definition.unit].filter(Boolean).join('\u00a0');
  const status = (point: PointState, now: number): string => {
    const age = formatAge(ageOf(point, now), language);
    const last = point.level === 'alarm' ? `, ${t('dashboard.lastAlarm')}` : point.level === 'warning' ? `, ${t('dashboard.lastWarning')}` : '';
    switch (conditionOf(point, now)) {
      case 'empty':
        return point.active ? t('dashboard.waiting') : t('dashboard.stopped');
      case 'stopped':
        return t('dashboard.stoppedAgo', { age }) + last;
      case 'stale':
        return t('dashboard.staleAgo', { age }) + last;
      default:
        if (point.level === 'normal' || point.limit === undefined) return '';
        return t(`dashboard.${point.level}${point.limitHigh ? 'Above' : 'Below'}`, { limit: limit(point, point.limit) });
    }
  };
  return { value, limit, status, language };
}

function StatusIcon({ point, now }: { point: PointState; now: number }) {
  const condition = conditionOf(point, now);
  const Icon = condition === 'stopped' || (condition === 'empty' && !point.active) ? Unplug : condition !== 'current' ? Clock : point.level === 'alarm' ? OctagonAlert : TriangleAlert;
  return <Icon className="db-icon" aria-hidden="true" />;
}

const toneOf = (point: PointState, now: number) => (conditionOf(point, now) !== 'current' ? 'stale' : point.level);

function Value({ point }: { point: PointState }) {
  const { t } = useTranslation();
  const { value } = usePointTexts();
  const text = value(point);
  if (text === null) return <span className="db-value db-words">{t('dashboard.noValue')}</span>;
  const unit = unitOf(point);
  return (
    <span className={`db-value ${typeof point.value === 'number' ? '' : 'db-words'}`} data-testid="tile-value">
      {text}
      {unit && <small>{unit}</small>}
    </span>
  );
}

function Tile({ tile, point, now, online, onOpen }: { tile: DashboardTile; point: PointState; now: number; online: boolean; onOpen: () => void }) {
  const { status } = usePointTexts();
  const tone = online ? toneOf(point, now) : 'offline';
  const text = online ? status(point, now) : '';
  return (
    <div className="db-tile" data-size={tile.size} data-tone={tone} data-testid="tile" id={tileElementId(tile.id)}>
      <div className="db-tile-in">
        <button type="button" className="db-name" onClick={onOpen}>
          {point.name}
        </button>
        <Value point={point} />
        {text && (
          <span className="db-status" data-testid="tile-status">
            <StatusIcon point={point} now={now} /> {text}
          </span>
        )}
      </div>
    </div>
  );
}

function Details({ tile, point, dashboardId, now, online, onClose }: { tile: DashboardTile; point: PointState; dashboardId: string; now: number; online: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const { limit, status, language } = usePointTexts();
  const dialog = useRef<HTMLDialogElement>(null);
  const [sure, setSure] = useState(false);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);

  const { alarmLow, warnLow, warnHigh, alarmHigh } = point.definition.limits;
  const limits = [
    alarmLow !== undefined && t('dashboard.alarmBelow', { limit: limit(point, alarmLow) }),
    warnLow !== undefined && t('dashboard.warningBelow', { limit: limit(point, warnLow) }),
    warnHigh !== undefined && t('dashboard.warningAbove', { limit: limit(point, warnHigh) }),
    alarmHigh !== undefined && t('dashboard.alarmAbove', { limit: limit(point, alarmHigh) }),
  ].filter((text): text is string => !!text);
  const text = online ? status(point, now) : '';

  const remove = async () => {
    if (!sure) return setSure(true);
    try {
      await removeTile(dashboardId, tile.id);
      onClose();
    } catch {
      setFailed(true);
      setSure(false);
    }
  };

  return (
    <dialog ref={dialog} className="db-dialog" onClose={onClose} onClick={(event) => event.target === dialog.current && dialog.current.close()} aria-labelledby="details-title" data-testid="tile-details">
      <header>
        <h2 id="details-title">{point.name}</h2>
        <button type="button" className="db-button" onClick={() => dialog.current?.close()}>
          {t('dashboard.close')}
        </button>
      </header>
      <Value point={point} />
      {text && (
        <p className="db-status">
          <StatusIcon point={point} now={now} /> {text}
        </p>
      )}
      <dl>
        <dt>{t('dashboard.point')}</dt>
        <dd>{point.path}</dd>
        {point.source && (
          <>
            <dt>{t('dashboard.source')}</dt>
            <dd>
              <a href={`/flow/${encodeURIComponent(point.source.flowId)}`}>{point.source.flowName || point.source.flowId}</a>
              {point.source.nodeName && `, ${point.source.nodeName}`}
            </dd>
          </>
        )}
        <dt>{t('dashboard.updated')}</dt>
        <dd>{!online ? t('dashboard.unknown') : point.updatedAt ? formatAge(ageOf(point, now), language) : t('dashboard.never')}</dd>
        {!!point.definition.expectedEvery && (
          <>
            <dt>{t('dashboard.expected')}</dt>
            <dd>{t('dashboard.seconds', { count: point.definition.expectedEvery })}</dd>
          </>
        )}
        {limits.length > 0 && (
          <>
            <dt>{t('dashboard.limits')}</dt>
            <dd>
              {limits.map((line) => (
                <div key={line}>{line}</div>
              ))}
            </dd>
          </>
        )}
      </dl>
      <button type="button" className="db-button" disabled={!online} onClick={() => void remove()} data-testid="tile-remove">
        {sure ? t('dashboard.removeSure') : t('dashboard.remove')}
      </button>
      {failed && <p role="alert">{t('dashboard.removeFailed')}</p>}
    </dialog>
  );
}

/** Scrolls to a tile and puts the focus on it. */
function jumpTo(tileId: string) {
  const element = document.getElementById(tileElementId(tileId));
  const calm = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
  element?.scrollIntoView({ block: 'center', behavior: calm ? 'auto' : 'smooth' });
  element?.querySelector('button')?.focus({ preventScroll: true });
}

/** One sentence that says how things are, with a way to every tile that needs a look. */
function Headline({ points, tiles, now }: { points: PointState[]; tiles: DashboardTile[]; now: number }) {
  const { t, i18n } = useTranslation();
  const status = useLiveStore((state) => state.status);
  const lastContact = useLiveStore((state) => state.lastContact);
  const { notices, missing } = summarize(points, now);

  if (status !== 'live') {
    return (
      <div className="db-headline" role="status">
        <h1>{t('dashboard.offline')}</h1>
        <p>{lastContact ? t('dashboard.offlineSince', { time: new Date(lastContact).toLocaleTimeString(i18n.language, { hour: '2-digit', minute: '2-digit' }) }) : t('dashboard.offlineNever')}</p>
      </div>
    );
  }
  const title = notices.length > 0 ? t('dashboard.notices', { count: notices.length }) : missing.length > 0 ? t('dashboard.missing', { count: missing.length }) : t('dashboard.allGood');
  return (
    <div className="db-headline">
      <h1 aria-live="polite">{title}</h1>
      {notices.length + missing.length === 0 && <p>{t('dashboard.values', { count: points.length })}</p>}
      {[...notices, ...missing].map((point) => (
        <button key={point.path} type="button" className="db-jump" data-tone={toneOf(point, now)} onClick={() => jumpTo(tiles.find((tile) => tile.point === point.path)!.id)}>
          <StatusIcon point={point} now={now} /> {point.name}
        </button>
      ))}
    </div>
  );
}

/** The dashboard page (/d/:id). */
export function DashboardApp({ id }: { id: string }) {
  const { t } = useTranslation();
  const { status, dashboard, points } = useLiveStore();
  const now = useServerTime();
  const [open, setOpen] = useState<string | null>(null);
  useEffect(() => connectDashboard(id), [id]);

  const title = dashboard?.name || t('dashboard.title');
  useEffect(() => {
    document.title = title;
  }, [title]);

  const tiles = useMemo(() => (dashboard?.sections ?? []).flatMap((section) => section.tiles).filter((tile) => points[tile.point]), [dashboard, points]);
  const shown = useMemo(() => [...new Set(tiles.map((tile) => tile.point))].map((path) => points[path]), [tiles, points]);
  const openTile = tiles.find((tile) => tile.id === open);
  const online = status === 'live';

  return (
    <main className="db-page" data-status={status} data-testid="dashboard">
      <nav className="db-nav">
        <span>{title}</span>
        <a href="/">{t('dashboard.editor')}</a>
      </nav>
      {status === 'missing' ? (
        <div className="db-headline">
          <h1>{t('dashboard.notFound')}</h1>
          <p>
            <a href={DASHBOARD_URL}>{t('dashboard.toHome')}</a>
          </p>
        </div>
      ) : status === 'connecting' ? (
        <div className="db-headline" role="status">
          <p>{t('dashboard.loading')}</p>
        </div>
      ) : online && tiles.length === 0 ? (
        <div className="db-headline">
          <h1>{t('dashboard.empty')}</h1>
          <p>{t('dashboard.emptyHint')}</p>
        </div>
      ) : (
        <Headline points={shown} tiles={tiles} now={now} />
      )}
      <div className="db-sections">
        {dashboard?.sections.map((section) => (
          <section key={section.id} aria-label={section.name || undefined}>
            {section.name && <h2>{section.name}</h2>}
            <div className="db-sheet">
              {section.tiles.map((tile) => points[tile.point] && <Tile key={tile.id} tile={tile} point={points[tile.point]} now={now} online={online} onOpen={() => setOpen(tile.id)} />)}
            </div>
          </section>
        ))}
      </div>
      {openTile && <Details key={openTile.id} tile={openTile} point={points[openTile.point]} dashboardId={id} now={now} online={online} onClose={() => setOpen(null)} />}
      <TokenPrompt />
    </main>
  );
}
