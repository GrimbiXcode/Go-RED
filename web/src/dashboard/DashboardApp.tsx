import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentType, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { TokenPrompt } from '../components/TokenPrompt';
import { getUser } from '../lib/auth';
import { DASHBOARD_URL, HOME_DASHBOARD } from '../lib/points';
import type { DashboardSummary, DashboardTile, PointState } from '../types/generated';
import { dashboardHref, fetchDashboards, mayEdit } from './api';
import { ageOf, formatAge, summarize } from './condition';
import { Dialog } from './Dialog';
import { HistoryView } from './History';
import { hasHistory } from './historyData';
import { firstOnSmall, loadDraft } from './draft';
import type { EditorProps } from './Editor';
import { connectDashboard, removeTile, useLiveStore } from './live';
import { usePointTexts, Value } from './texts';
import { StatusIcon, Tile, tileElementId, toneOf } from './Tile';

/** Below this width of the page a dashboard counts as shown on a small screen. */
export const SMALL_WIDTH = 560;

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

function Details({ tile, point, dashboardId, now, online, onClose }: { tile: DashboardTile; point: PointState; dashboardId: string; now: number; online: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const { limit, status, target, language } = usePointTexts();
  const [sure, setSure] = useState(false);
  const [failed, setFailed] = useState(false);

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
    <Dialog title={point.name} onClose={onClose} testId="tile-details">
      <Value point={point} />
      {text && (
        <p className="db-status">
          <StatusIcon point={point} now={now} /> {text}
        </p>
      )}
      {point.definition.control && !point.listening && online && <p className="db-status">{t('dashboard.notListening')}</p>}
      {hasHistory(point) && <HistoryView point={point} />}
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
        {point.command && (
          <>
            <dt>{t('dashboard.lastCommand')}</dt>
            <dd data-testid="last-command">
              {[target(point, point.command.value), point.command.user, formatAge(Math.max(0, now - Date.parse(point.command.at)), language), t(`dashboard.commandStatus.${point.command.status}`)].filter(Boolean).join(', ')}
            </dd>
          </>
        )}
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
    </Dialog>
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

/** Whether the page is narrow, whatever the device. */
function useSmall(page: RefObject<HTMLElement>): boolean {
  const [small, setSmall] = useState(false);
  useLayoutEffect(() => {
    const element = page.current!;
    const measure = () => setSmall(element.clientWidth > 0 && element.clientWidth < SMALL_WIDTH);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [page]);
  return small;
}

/** Every dashboard of the server, the start dashboard first; renewed with every version of the open one. */
function useDashboards(live: boolean, revision: number | undefined): DashboardSummary[] {
  const [list, setList] = useState<DashboardSummary[]>([]);
  useEffect(() => {
    if (!live) return;
    let active = true;
    fetchDashboards()
      .then((all) => active && setList([...all.filter((d) => d.id === HOME_DASHBOARD), ...all.filter((d) => d.id !== HOME_DASHBOARD)]))
      .catch(() => undefined); // The links are a convenience.
    return () => {
      active = false;
    };
  }, [live, revision]);
  return list;
}

/** Hides editing from somebody who may only look. */
function useMayEdit(): boolean {
  const [may, setMay] = useState(true);
  useEffect(() => {
    let active = true;
    if (getUser()) void mayEdit().then((answer) => active && setMay(answer));
    return () => {
      active = false;
    };
  }, []);
  return may;
}

/** The dashboard page (/d/:id). */
export function DashboardApp({ id }: { id: string }) {
  const { t } = useTranslation();
  const { status, dashboard, points } = useLiveStore();
  const now = useServerTime();
  const [open, setOpen] = useState<string | null>(null);
  const page = useRef<HTMLElement>(null);
  const small = useSmall(page);
  // Editing is a chunk of its own, so the page that only shows stays small.
  const [Editor, setEditor] = useState<ComponentType<EditorProps> | null>(null);
  const [editing, setEditing] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  useEffect(() => connectDashboard(id), [id]);

  const online = status === 'live';
  const dashboards = useDashboards(online, dashboard?.revision);
  const canEdit = useMayEdit();
  const title = dashboard?.name || t('dashboard.title');
  useEffect(() => {
    document.title = title;
  }, [title]);

  const sections = useMemo(() => {
    const all = dashboard?.sections ?? [];
    return (small ? firstOnSmall(all, t('dashboard.first')) : all).filter((section) => section.tiles.length > 0);
  }, [dashboard, small, t]);
  const tiles = useMemo(() => sections.flatMap((section) => section.tiles).filter((tile) => points[tile.point]), [sections, points]);
  const shown = useMemo(() => [...new Set(tiles.map((tile) => tile.point))].map((path) => points[path]), [tiles, points]);
  const openTile = tiles.find((tile) => tile.id === open);

  const edit = async () => {
    setLoadFailed(false);
    try {
      const chunk = await import('./Editor');
      setEditor(() => chunk.Editor);
      setEditing(true);
    } catch {
      setLoadFailed(true); // The server may have a newer version than this page.
    }
  };

  return (
    <main ref={page} className="db-page" data-status={status} data-testid="dashboard">
      <nav className="db-nav">
        {dashboards.length > 1 ? (
          <span className="db-links">
            {dashboards.map((entry) => (
              <a key={entry.id} href={dashboardHref(entry.id)} aria-current={entry.id === id ? 'page' : undefined}>
                {(entry.id === id ? dashboard?.name : entry.name) || t('dashboard.title')}
              </a>
            ))}
          </span>
        ) : (
          <span>{title}</span>
        )}
        <span className="db-actions">
          {canEdit && online && !editing && (
            <button type="button" onClick={() => void edit()} data-testid="dashboard-edit">
              {loadDraft(id) ? t('dashboard.edit.continue') : t('dashboard.edit.start')}
            </button>
          )}
          <a href="/">{t('dashboard.editor')}</a>
        </span>
      </nav>
      {loadFailed && <p role="alert">{t('dashboard.edit.loadFailed')}</p>}
      {editing && Editor && dashboard && status !== 'missing' ? (
        <Editor id={id} published={dashboard} now={now} online={online} onClose={() => setEditing(false)} />
      ) : (
        <>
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
            {sections.map((section) => (
              <section key={section.id} aria-label={section.name || undefined}>
                {section.name && <h2>{section.name}</h2>}
                <div className="db-sheet">
                  {section.tiles.map((tile) => points[tile.point] && <Tile key={tile.id} tile={tile} point={points[tile.point]} now={now} online={online} onOpen={() => setOpen(tile.id)} />)}
                </div>
              </section>
            ))}
          </div>
          {openTile && <Details key={openTile.id} tile={openTile} point={points[openTile.point]} dashboardId={id} now={now} online={online} onClose={() => setOpen(null)} />}
        </>
      )}
      <TokenPrompt />
    </main>
  );
}
