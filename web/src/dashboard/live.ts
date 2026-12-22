import { create } from 'zustand';
import { authHeaders, authRequired, wsProtocols } from '../lib/auth';
import type { AnswerRequest, CommandRequest, Dashboard, LiveMessage, Notice, PointState } from '../types/generated';

/**
 * The connection of the dashboard page: one socket per page that carries
 * the points of the open dashboard (docs/PROTOCOL.md, "Live values").
 * Nothing is kept across a reload, so the page never shows a value it did
 * not get from the server in this visit.
 */

export type LiveStatus = 'connecting' | 'live' | 'offline' | 'missing' | 'forbidden';

interface LiveState {
  status: LiveStatus;
  dashboard: Dashboard | null;
  points: Record<string, PointState>;
  /** What flows tell and ask, in the order it came. */
  notices: Notice[];
  /** Server clock minus browser clock in ms: ages do not depend on the browser's clock being right. */
  clockOffset: number;
  /** When the last message arrived, by the server's clock; 0 before the first one. */
  lastContact: number;
}

const initial: LiveState = { status: 'connecting', dashboard: null, points: {}, notices: [], clockOffset: 0, lastContact: 0 };

export const useLiveStore = create<LiveState>(() => initial);

/** The server sends something at least every 10 s; after this long without, the connection is taken for lost. */
export const SILENCE_MS = 25_000;
const RETRY_MIN_MS = 1000;
const RETRY_MAX_MS = 15_000;

const dashboardUrl = (id: string) => `/api/dashboards/${encodeURIComponent(id)}`;

/** Applies a message of the server. */
export function applyMessage(message: LiveMessage): void {
  const serverTime = Date.parse(message.serverTime);
  useLiveStore.setState((state) => {
    const base = { status: 'live' as const, clockOffset: serverTime - Date.now(), lastContact: serverTime };
    const incoming = Object.fromEntries(message.points.map((point) => [point.path, point]));
    if (message.type === 'snapshot') return { ...base, dashboard: message.dashboard ?? state.dashboard, points: incoming, notices: message.notices ?? [] };
    if (message.type === 'notices') return { ...base, notices: message.notices ?? [] };
    return message.points.length > 0 ? { ...base, points: { ...state.points, ...incoming } } : base;
  });
}

/** Connects to a dashboard and stays connected; returns a function that ends it. */
export function connectDashboard(id: string): () => void {
  let ended = false;
  let socket: WebSocket | null = null;
  let retryTimer: ReturnType<typeof setTimeout> | undefined;
  let delay = RETRY_MIN_MS;
  let heard = 0;
  let attempt = 0;

  const lost = () => {
    if (ended) return;
    if (socket) {
      socket.onopen = socket.onmessage = socket.onclose = null;
      socket.close();
      socket = null;
    }
    useLiveStore.setState({ status: 'offline' });
    clearTimeout(retryTimer);
    retryTimer = setTimeout(() => void open(), delay);
    delay = Math.min(delay * 2, RETRY_MAX_MS);
  };

  const open = async () => {
    const mine = ++attempt;
    const current = () => !ended && mine === attempt;
    // A refused socket does not say why; an ordinary request does.
    try {
      const response = await fetch(dashboardUrl(id), { headers: authHeaders() });
      if (!current()) return;
      if (response.status === 401) return authRequired();
      if (response.status === 404) return useLiveStore.setState({ status: 'missing' });
      if (response.status === 403) return useLiveStore.setState({ status: 'forbidden' });
      if (!response.ok) return lost();
    } catch {
      if (current()) lost();
      return;
    }
    const scheme = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    socket = new WebSocket(`${scheme}//${window.location.host}${dashboardUrl(id)}/live`, wsProtocols());
    heard = Date.now();
    socket.onmessage = (event) => {
      heard = Date.now();
      delay = RETRY_MIN_MS;
      applyMessage(JSON.parse(String(event.data)) as LiveMessage);
    };
    socket.onclose = lost;
  };

  /** Checks at once when the page comes back or the network does, instead of waiting for a timer. */
  const check = () => {
    if (socket) {
      if (Date.now() - heard > SILENCE_MS) lost();
    } else if (useLiveStore.getState().status === 'offline') {
      clearTimeout(retryTimer);
      delay = RETRY_MIN_MS;
      void open();
    }
  };
  const watchdog = setInterval(() => socket && check(), 2000);
  const onVisible = () => document.visibilityState === 'visible' && check();
  window.addEventListener('online', check);
  window.addEventListener('offline', lost);
  document.addEventListener('visibilitychange', onVisible);

  useLiveStore.setState(initial);
  void open();
  return () => {
    ended = true;
    clearTimeout(retryTimer);
    clearInterval(watchdog);
    window.removeEventListener('online', check);
    window.removeEventListener('offline', lost);
    document.removeEventListener('visibilitychange', onVisible);
    if (socket) {
      socket.onmessage = socket.onclose = null;
      socket.close();
    }
  };
}

/** Takes a tile off the dashboard; the server sends the changed dashboard to every open page. */
export async function removeTile(dashboardId: string, tileId: string): Promise<void> {
  const response = await fetch(`${dashboardUrl(dashboardId)}/tiles/${encodeURIComponent(tileId)}`, { method: 'DELETE', headers: authHeaders() });
  if (response.status === 401) authRequired();
  if (!response.ok) throw new Error(response.statusText);
}

/** Why a command did nothing, or (`noAnswer`) may have done nothing. */
export type Refusal = 'forbidden' | 'notTaken' | 'invalid' | 'noAnswer';

const REQUEST_TIMEOUT_MS = 5000;

/** Sends something once; `taken` gets the answer of the server when it took it. */
async function sendOnce(path: string, body: unknown, taken?: (response: Response) => Promise<void>): Promise<Refusal | null> {
  const abort = new AbortController();
  const timer = setTimeout(() => abort.abort(), REQUEST_TIMEOUT_MS);
  try {
    const response = await fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...authHeaders() },
      body: JSON.stringify(body),
      signal: abort.signal,
    });
    if (response.status === 401) authRequired();
    if (response.status === 401 || response.status === 403) return 'forbidden';
    if (response.status === 404 || response.status === 409) return 'notTaken';
    if (response.status === 400) return 'invalid';
    if (!response.ok) return 'noAnswer';
    await taken?.(response);
    return null;
  } catch {
    return 'noAnswer';
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Asks the server to operate a point of the open dashboard. A command is sent
 * once and never kept for later; `issuedAt` lets the server refuse one that
 * was held up on the way. Returns null when the server took it.
 */
export async function operate(path: string, value: PointState['value']): Promise<Refusal | null> {
  const { dashboard, clockOffset } = useLiveStore.getState();
  if (!dashboard) return 'notTaken';
  const body: CommandRequest = { point: path, value, issuedAt: new Date(Date.now() + clockOffset).toISOString() };
  return sendOnce(`${dashboardUrl(dashboard.id)}/commands`, body, async (response) => {
    const point = (await response.json()) as PointState;
    // The socket may have been faster and know more.
    useLiveStore.setState((state) => ((state.points[path]?.command?.id ?? 0) >= (point.command?.id ?? 0) ? {} : { points: { ...state.points, [path]: point } }));
  });
}

/** Answers a question of a flow; null when the answer counts. */
export async function answerQuestion(question: string, value: AnswerRequest['value']): Promise<Refusal | null> {
  const { dashboard } = useLiveStore.getState();
  if (!dashboard) return 'notTaken';
  return sendOnce(`${dashboardUrl(dashboard.id)}/answers`, { question, value } satisfies AnswerRequest);
}
