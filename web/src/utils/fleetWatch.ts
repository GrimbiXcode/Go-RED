import { authHeaders, authRequired, wsProtocols } from '../lib/auth';
import type { DebugMessage, FleetWatchMessage, LogEntry } from '../types/generated';

/** What the log or debug output of a server in the fleet shows (docs/PROTOCOL.md, "Fleet"). */
export type WatchState = 'connecting' | 'live' | 'offline' | 'denied' | 'busy' | 'gone' | 'forbidden';

export interface Watched {
  state: WatchState;
  log: LogEntry[];
  debug: DebugMessage[];
  /** Entries that came too fast and are lost. */
  missed: number;
  /** All entries since the beginning, also those no longer kept. */
  count: number;
}

export const nothingWatched: Watched = { state: 'connecting', log: [], debug: [], missed: 0, count: 0 };

/** How many entries the page keeps. */
export const KEPT = 2000;
/** The hub sends something every 10 s; after this long without, the connection is taken for lost. */
const SILENCE_MS = 25_000;
const RETRY_MS = 3000;

/** Adds what a message brings. */
export function addWatched(was: Watched, message: FleetWatchMessage): Watched {
  if (message.type === 'end') {
    const reason = message.reason as WatchState;
    return { ...was, state: ['denied', 'busy', 'gone'].includes(reason) ? reason : 'offline' };
  }
  const log = message.log ?? [];
  const debug = message.debug ?? [];
  return {
    state: 'live',
    log: log.length > 0 ? [...was.log, ...log].slice(-KEPT) : was.log,
    debug: debug.length > 0 ? [...was.debug, ...debug].slice(-KEPT) : was.debug,
    missed: was.missed + (message.missed ?? 0),
    count: was.count + log.length + debug.length,
  };
}

/**
 * Watches the log of a server, or the debug output of a flow there, and
 * connects again when the connection is lost. Every connection begins with
 * the entries before it, so what was there is replaced. Returns a function
 * that ends it.
 */
export function watchServer(id: string, what: 'log' | 'debug', flow: string | undefined, onChange: (watched: Watched) => void): () => void {
  const base = import.meta.env?.VITE_API_BASE_URL || '/api';
  let ended = false;
  let socket: WebSocket | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let heard = 0;
  let now = nothingWatched;
  const show = (next: Watched) => {
    now = next;
    onChange(next);
  };

  const drop = () => {
    if (!socket) return;
    socket.onmessage = socket.onclose = null;
    socket.close();
    socket = null;
  };
  const again = () => {
    drop();
    if (ended) return;
    show({ ...now, state: 'offline' });
    clearTimeout(timer);
    timer = setTimeout(() => void open(), RETRY_MS);
  };
  const open = async () => {
    // A refused socket does not say why; an ordinary request does.
    try {
      const response = await fetch(`${base}/fleet`, { headers: authHeaders() });
      if (ended) return;
      if (response.status === 401) return authRequired();
      if (response.status === 403) return show({ ...now, state: 'forbidden' });
      if (!response.ok) return again();
    } catch {
      return again();
    }
    const url = new URL(`${base}/fleet/servers/${encodeURIComponent(id)}/watch`, window.location.href);
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
    url.searchParams.set('what', what);
    if (flow) url.searchParams.set('flow', flow);
    socket = new WebSocket(url.toString(), wsProtocols());
    heard = Date.now();
    let first = true;
    socket.onmessage = (event) => {
      heard = Date.now();
      const message = JSON.parse(String(event.data)) as FleetWatchMessage;
      const next = addWatched(first && message.type !== 'end' ? nothingWatched : now, message);
      first = first && message.type === 'end';
      if (message.type !== 'end') return show(next);
      if (next.state === 'offline') return again();
      drop();
      show(next);
    };
    socket.onclose = again;
  };
  const watchdog = setInterval(() => {
    if (socket && Date.now() - heard > SILENCE_MS) again();
  }, 2000);

  show(nothingWatched);
  void open();
  return () => {
    ended = true;
    clearTimeout(timer);
    clearInterval(watchdog);
    drop();
  };
}
