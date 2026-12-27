import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Pause, Play } from 'lucide-react';
import type { FleetFlow, LogEntry } from '../types/generated';
import { nothingWatched, watchServer, type Watched } from '../utils/fleetWatch';
import { SHARED_FLOW_ID } from '../store/sharedStore';
import { DebugEntry, filterDebug } from './DebugPanel';
import { Dialog } from './Dialog';

const LEVELS = ['DEBUG', 'INFO', 'WARN', 'ERROR'];
const levelClass: Record<string, string> = { ERROR: 'text-danger-text', WARN: 'text-warn-text', DEBUG: 'text-faint' };
const field = 'px-2 py-1 text-xs border border-line rounded bg-panel text-fg placeholder:text-faint focus:outline-none focus:ring-2 focus:ring-accent';

/** The lines of at least a level that have the text. */
export function filterLog(entries: LogEntry[], level: string, query: string): LogEntry[] {
  const least = LEVELS.indexOf(level);
  const needle = query.trim().toLowerCase();
  // A level in between, such as INFO+1, counts as the one below.
  return entries.filter((e) => LEVELS.findIndex((l) => e.level.startsWith(l)) >= least && (!needle || `${e.text} ${e.attributes ?? ''}`.toLowerCase().includes(needle)));
}

function LogLine({ entry }: { entry: LogEntry }) {
  const { i18n } = useTranslation();
  const time = new Date(entry.time).toLocaleString(i18n.language, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' });
  return (
    <div className="flex gap-2 px-2 py-0.5 font-mono text-2xs leading-4 hover:bg-panel" data-testid="watch-line">
      <span className="shrink-0 text-muted">{time}</span>
      <span className={`shrink-0 w-10 ${levelClass[entry.level] ?? 'text-muted'}`}>{entry.level}</span>
      <span className="min-w-0 break-words whitespace-pre-wrap text-fg">
        {entry.text}
        {entry.attributes && <span className="text-muted"> {entry.attributes}</span>}
      </span>
    </div>
  );
}

export interface ServerWatchProps {
  server: { id: string; name: string };
  what: 'log' | 'debug';
  flows: FleetFlow[];
  onClose: () => void;
}

/** The log of a server in the fleet, or the debug output of one of its flows, as it comes. */
export function ServerWatch({ server, what, flows, onClose }: ServerWatchProps) {
  const { t } = useTranslation();
  const [flow, setFlow] = useState(() => (flows.find((f) => f.status === 'running') ?? flows[0])?.id ?? '');
  const [watched, setWatched] = useState<Watched>(nothingWatched);
  const [frozen, setFrozen] = useState<Watched | null>(null);
  const [level, setLevel] = useState('INFO');
  const [query, setQuery] = useState('');
  const list = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);

  useEffect(() => {
    setFrozen(null);
    atEnd.current = true;
    if (what === 'debug' && !flow) return;
    return watchServer(server.id, what, what === 'debug' ? flow : undefined, setWatched);
  }, [server.id, what, flow]);

  const source = frozen ?? watched;
  const lines = useMemo(() => filterLog(source.log, level, query), [source.log, level, query]);
  const messages = useMemo(() => filterDebug(source.debug, query), [source.debug, query]);
  const total = what === 'log' ? source.log.length : source.debug.length;
  const shown = what === 'log' ? lines.length : messages.length;
  useEffect(() => {
    if (list.current && atEnd.current) list.current.scrollTop = list.current.scrollHeight;
  }, [lines, messages]);

  const state = watched.state;
  return (
    <Dialog title={t(`fleet.watch.${what}Title`, { name: server.name })} onClose={onClose} testId="server-watch" size="full">
      <div className="h-full flex flex-col">
        <div className="flex flex-wrap items-center gap-2 p-2 border-b border-line">
          <span className="flex items-center gap-1.5 text-xs text-muted" data-testid="watch-state" data-state={state}>
            <span className={`w-2 h-2 rounded-full ${state === 'live' ? 'bg-ok' : 'bg-faint'}`} aria-hidden="true" />
            {t(`fleet.watch.short.${state === 'live' || state === 'connecting' ? state : 'ended'}`)}
          </span>
          {what === 'debug' ? (
            <select className={`${field} max-w-[40%]`} value={flow} onChange={(event) => setFlow(event.target.value)} aria-label={t('fleet.watch.flow')}>
              {flows.map((f) => (
                <option key={f.id} value={f.id}>
                  {f.name}
                </option>
              ))}
            </select>
          ) : (
            <select className={field} value={level} onChange={(event) => setLevel(event.target.value)} aria-label={t('fleet.watch.level')}>
              {LEVELS.map((l) => (
                <option key={l} value={l}>
                  {t(`fleet.watch.levels.${l}`)}
                </option>
              ))}
            </select>
          )}
          <input type="search" className={`${field} flex-1 min-w-32`} value={query} onChange={(event) => setQuery(event.target.value)} placeholder={t('debug.filter')} aria-label={t('debug.filter')} />
          <button
            type="button"
            className={`w-7 h-7 flex items-center justify-center rounded hover:bg-surface hover:text-fg ${frozen ? 'text-warn-text' : 'text-muted'}`}
            onClick={() => setFrozen(frozen ? null : watched)}
            aria-pressed={!!frozen}
            aria-label={frozen ? t('debug.resume') : t('debug.pause')}
            title={frozen ? t('debug.resume') : t('debug.pause')}
          >
            {frozen ? <Play className="w-3.5 h-3.5" aria-hidden="true" /> : <Pause className="w-3.5 h-3.5" aria-hidden="true" />}
          </button>
        </div>
        {frozen && <div className="px-2 py-1 text-2xs bg-warn-soft text-warn-text border-b border-line">{t('debug.paused', { count: Math.max(0, watched.count - frozen.count) })}</div>}
        {state !== 'live' && state !== 'connecting' && (
          <p className="px-2 py-1 text-xs bg-warn-soft text-warn-text border-b border-line" role="status">
            {t(`fleet.watch.${state}`)}
          </p>
        )}
        <div
          ref={list}
          className="flex-1 min-h-0 overflow-y-auto bg-surface p-2"
          onScroll={(event) => {
            const el = event.currentTarget;
            atEnd.current = el.scrollHeight - el.scrollTop - el.clientHeight < 8;
          }}
        >
          {shown === 0 ? (
            <div className="text-center py-4 text-xs text-muted">{total > 0 ? t('debug.noMatch') : what === 'debug' && !flow ? t('fleet.watch.noFlows') : t('debug.empty')}</div>
          ) : what === 'log' ? (
            lines.map((entry) => <LogLine key={entry.id} entry={entry} />)
          ) : (
            <div className="space-y-1.5">
              {messages.map((m) => {
                const label = m.nodeName || m.nodeType || m.nodeId;
                return <DebugEntry key={m.id} message={m} label={m.flowId === SHARED_FLOW_ID ? `${label} · ${t('configNodes.shared')}` : label} />;
              })}
            </div>
          )}
        </div>
        <div className="px-2 py-1 border-t border-line text-2xs text-muted bg-sunken">
          {t('debug.showing', { count: shown })}
          {shown !== total && ` ${t('debug.ofTotal', { total })}`}
          {source.missed > 0 && <span className="text-warn-text"> · {t('fleet.watch.missed', { count: source.missed })}</span>}
        </div>
      </div>
    </Dialog>
  );
}
