import { useCallback, useEffect, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, Server } from 'lucide-react';
import { ApiError, changeHubAccess, fetchFleet, fetchHub, inviteServer, joinHub, leaveHub, removeServer } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { isAdministrator, useAccessStore } from '../lib/access';
import { matchesServer } from '../lib/fleet';
import { useStandbyStore } from '../store/standbyStore';
import type { Fleet, FleetInvitation, FleetServer, HubAccess, HubLink } from '../types/generated';
import { inputClass } from './config/types';
import { Dialog } from './Dialog';
import { FleetRollouts } from './FleetRollouts';
import { FleetStandby } from './FleetStandby';
import { standbyReason } from './StandbyHint';
import { ServerWatch } from './ServerWatch';

const primary = 'px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed';
const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft disabled:opacity-50 disabled:cursor-not-allowed';
const tabClass = (active: boolean) => `px-3 py-2 text-sm border-b-2 -mb-px ${active ? 'border-accent text-fg font-medium' : 'border-transparent text-muted hover:text-fg'}`;

/** How often the open dialog reads the state again. */
const REFRESH_MS = 5000;

const ERRORS = ['code', 'known', 'self', 'request', 'full', 'logins', 'url', 'insecure', 'certificate', 'joined', 'notjoined', 'unreachable', 'untrusted', 'nohub', 'held', 'member'];
const PROBLEMS = ['unreachable', 'untrusted', 'nohub', 'rejected', 'replaced'];

function useFleetError() {
  const { t } = useTranslation();
  return useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.code && ERRORS.includes(err.code)) return t(`fleet.error.${err.code}`);
      if (err instanceof ApiError && err.status === 403) return t('fleet.forbidden');
      return errorMessage(err);
    },
    [t],
  );
}

function useMoment() {
  const { i18n } = useTranslation();
  return (value: string) => new Date(value).toLocaleString(i18n.language, { dateStyle: 'medium', timeStyle: 'short' });
}

function Alert({ children }: { children: ReactNode }) {
  return (
    <p className="text-sm text-danger" role="alert">
      {children}
    </p>
  );
}

function Invitation({ invitation }: { invitation: FleetInvitation }) {
  const { t } = useTranslation();
  const moment = useMoment();
  return (
    <div className="border border-line rounded p-3 space-y-2 text-sm text-fg" data-testid="fleet-invitation">
      <p>{t('fleet.howTo')}</p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1">
        <dt className="text-muted">{t('fleet.address')}</dt>
        <dd className="font-mono select-all break-all">{window.location.origin}</dd>
        <dt className="text-muted">{t('fleet.code')}</dt>
        <dd className="font-mono text-lg select-all">{invitation.code}</dd>
      </dl>
      <p className="text-xs text-muted">{t('fleet.codeHint', { time: moment(invitation.expires) })}</p>
      {window.location.protocol !== 'https:' && <p className="text-xs text-warn">{t('fleet.needsHttps')}</p>}
    </div>
  );
}

const NOTHING: HubAccess = { log: false, debug: false, rollout: false, standby: false };

function Details({ server }: { server: FleetServer }) {
  const { t } = useTranslation();
  const moment = useMoment();
  const administrator = useAccessStore(isAdministrator);
  const [watching, setWatching] = useState<'log' | 'debug' | null>(null);
  const allow = server.status?.allow ?? NOTHING;
  const status = server.status;
  return (
    <div className="mt-2 space-y-2 text-xs text-fg" data-testid="fleet-details">
      {!server.online && status && <p className="text-muted">{t('fleet.lastKnown')}</p>}
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5">
        <dt className="text-muted">{t('fleet.id')}</dt>
        <dd className="font-mono break-all">{server.id}</dd>
        <dt className="text-muted">{t('fleet.joined')}</dt>
        <dd>{server.invitedBy ? t('fleet.joinedBy', { time: moment(server.joined), user: server.invitedBy }) : moment(server.joined)}</dd>
        {status && (
          <>
            <dt className="text-muted">{t('fleet.system')}</dt>
            <dd>{`${status.os}/${status.arch}, ${status.variant}`}</dd>
            <dt className="text-muted">{t('fleet.started')}</dt>
            <dd>{moment(status.started)}</dd>
            {status.certificateEnds && (
              <>
                <dt className="text-muted">{t('fleet.certificate')}</dt>
                <dd>{moment(status.certificateEnds)}</dd>
              </>
            )}
          </>
        )}
      </dl>
      {status && status.flows.length > 0 && (
        <ul className="space-y-0.5">
          {status.flows.map((flow) => (
            <li key={flow.id} className="flex gap-2">
              <span className="flex-1 min-w-0 truncate">{flow.name}</span>
              <span className={flow.status === 'running' ? 'text-ok' : flow.status === 'error' ? 'text-danger' : 'text-muted'}>{t(`fleet.flow.${flow.status}`, { defaultValue: flow.status })}</span>
            </li>
          ))}
        </ul>
      )}
      {administrator && server.online && status && (
        <div className="flex flex-wrap items-center gap-2">
          {allow.log && (
            <button className={quiet} onClick={() => setWatching('log')}>
              {t('fleet.watch.log')}
            </button>
          )}
          {allow.debug && (
            <button className={quiet} onClick={() => setWatching('debug')}>
              {t('fleet.watch.debug')}
            </button>
          )}
          {!(allow.log && allow.debug) && <span className="text-muted">{t(allow.log ? 'fleet.watch.noDebug' : allow.debug ? 'fleet.watch.noLog' : 'fleet.watch.nothing')}</span>}
        </div>
      )}
      {watching && <ServerWatch server={{ id: server.id, name: server.name || server.id }} what={watching} flows={status?.flows ?? []} onClose={() => setWatching(null)} />}
    </div>
  );
}

function ServerRow({ server, removable, onRemoved, onError }: { server: FleetServer; removable: boolean; onRemoved: () => void; onError: (err: unknown) => void }) {
  const { t } = useTranslation();
  const moment = useMoment();
  const [open, setOpen] = useState(false);
  const [asked, setAsked] = useState(false);
  const status = server.status;
  const name = server.name || server.id;

  const state = server.online ? 'online' : !server.since ? 'never' : server.stopped ? 'stopped' : 'offline';
  const facts = [t(`fleet.state.${state}`, { time: server.since ? moment(server.since) : '' })];
  if (server.version) facts.push(t('fleet.version', { version: server.version }));
  if (server.online && status) facts.push(t('fleet.flows', { running: status.flows.filter((f) => f.status === 'running').length, all: status.flows.length }));
  if (server.online && status?.queued) facts.push(t('fleet.queued', { count: status.queued }));

  const warnings: string[] = [];
  if (server.twice) warnings.push(t('fleet.twice'));
  if (server.online && status) {
    if (!status.ready) warnings.push(t('fleet.notReady'));
    for (const fault of status.faults) warnings.push([fault.node, fault.topic, fault.text].filter(Boolean).join(': '));
    if (status.failed) warnings.push(t('fleet.failed', { count: status.failed }));
  }

  const remove = async () => {
    if (!asked) return setAsked(true);
    setAsked(false);
    try {
      await removeServer(server.id);
      onRemoved();
    } catch (err) {
      onError(err);
    }
  };

  const dot = server.online ? (warnings.length > 0 ? 'bg-warn' : 'bg-ok') : state === 'offline' ? 'bg-danger' : 'bg-faint';
  return (
    <li className="px-3 py-2" data-testid="fleet-server" data-state={state}>
      <div className="flex items-start gap-3">
        <button className="mt-0.5 text-muted hover:text-fg" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={t('fleet.details', { name })}>
          {open ? <ChevronDown className="w-4 h-4" aria-hidden="true" /> : <ChevronRight className="w-4 h-4" aria-hidden="true" />}
        </button>
        <span className={`mt-1.5 w-2 h-2 rounded-full shrink-0 ${dot}`} aria-hidden="true" />
        <div className="flex-1 min-w-0 text-sm text-fg">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="font-medium break-words min-w-0">{name}</span>
            {Object.entries(server.labels).map(([key, value]) => (
              <span key={key} className="px-1.5 rounded bg-sunken text-xs text-muted">{`${key}=${value}`}</span>
            ))}
          </div>
          <div className="text-xs text-muted">{facts.join(' · ')}</div>
          {warnings.map((text, i) => (
            <div key={i} className="text-xs text-warn break-words">
              {text}
            </div>
          ))}
          {open && <Details server={server} />}
        </div>
        {removable && (
          <button className={`${quiet} ${asked ? 'border-danger text-danger' : ''}`} onClick={() => void remove()} onBlur={() => setAsked(false)} aria-label={asked ? undefined : t('fleet.removeName', { name })}>
            {asked ? t('fleet.removeSure') : t('fleet.remove')}
          </button>
        )}
      </div>
    </li>
  );
}

/** The servers this one is the hub of. */
function Servers({ fleet, onChanged }: { fleet: Fleet; onChanged: () => void }) {
  const { t } = useTranslation();
  const administrator = useAccessStore(isAdministrator);
  const describe = useFleetError();
  const [query, setQuery] = useState('');
  const [invitation, setInvitation] = useState<FleetInvitation | null>(null);
  const [error, setError] = useState('');

  const invite = async () => {
    setError('');
    try {
      setInvitation(await inviteServer());
    } catch (err) {
      setError(describe(err));
    }
  };

  if (!fleet.logins) return <p className="p-4 text-sm text-muted">{t('fleet.noLogins')}</p>;
  const shown = fleet.servers.filter((server) => matchesServer(server, query));
  return (
    <div className="p-4 space-y-4">
      <p className="text-sm text-muted">{t('fleet.intro')}</p>
      {error && <Alert>{error}</Alert>}
      {fleet.servers.length > 0 && (
        <>
          <div className="flex items-center gap-3">
            <input type="search" className={inputClass} value={query} onChange={(event) => setQuery(event.target.value)} placeholder={t('fleet.search')} aria-label={t('fleet.search')} />
            <span className="text-xs text-muted whitespace-nowrap">{t('fleet.online', { online: fleet.servers.filter((s) => s.online).length, all: fleet.servers.length })}</span>
          </div>
          {shown.length > 0 ? (
            <ul className="divide-y divide-line border border-line rounded">
              {shown.map((server) => (
                <ServerRow key={server.id} server={server} removable={administrator} onRemoved={onChanged} onError={(err) => setError(describe(err))} />
              ))}
            </ul>
          ) : (
            <p className="text-sm text-muted">{t('fleet.noMatch')}</p>
          )}
        </>
      )}
      {invitation && <Invitation invitation={invitation} />}
      {administrator && (
        <button className={primary} onClick={() => void invite()}>
          {invitation ? t('fleet.inviteNext') : t('fleet.invite')}
        </button>
      )}
    </div>
  );
}

/** The hub of this server: join one, see the connection, leave it. */
function Hub({ hub, onChange, onDirty }: { hub: HubLink; onChange: (hub: HubLink) => void; onDirty: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const moment = useMoment();
  const administrator = useAccessStore(isAdministrator);
  const describe = useFleetError();
  const [url, setUrl] = useState('');
  const [code, setCode] = useState('');
  const [ca, setCa] = useState('');
  const [asked, setAsked] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [untold, setUntold] = useState(false);
  const [alone, setAlone] = useState(false);
  const standby = useStandbyStore((state) => state.standby);
  const loadStandby = useStandbyStore((state) => state.load);
  const held = !!standby?.held;

  const dirty = !hub.url && !!(url || code || ca);
  useEffect(() => {
    onDirty(dirty);
    return () => onDirty(false);
  }, [dirty, onDirty]);

  const act = async (what: () => Promise<void>) => {
    setBusy(true);
    setError('');
    try {
      await what();
    } catch (err) {
      setError(describe(err));
    }
    setBusy(false);
  };
  const join = (event: FormEvent) => {
    event.preventDefault();
    void act(async () => {
      onChange(await joinHub({ url: url.trim(), code: code.trim(), ca: ca.trim() || undefined }));
      setUntold(false);
      setUrl('');
      setCode('');
      setCa('');
    });
  };
  const leave = () => {
    if (!asked) return setAsked(true);
    setAsked(false);
    void act(async () => {
      const { told } = await leaveHub(held);
      setUntold(!told && hub.problem !== 'rejected');
      onChange({ url: '', connected: false, allow: NOTHING });
      if (held) await loadStandby();
    });
  };

  const runAlone = () => {
    setAlone(false);
    void act(async () => {
      onChange(await changeHubAccess({ ...(hub.allow ?? NOTHING), standby: false }, true));
      await loadStandby();
    });
  };

  if (hub.url) {
    const allow = hub.allow ?? NOTHING;
    const problem = hub.problem && PROBLEMS.includes(hub.problem) ? t(held && hub.problem === 'unreachable' ? 'fleet.standby.unreachable' : `fleet.problem.${hub.problem}`) : hub.connected ? '' : t('fleet.connecting');
    return (
      <div className="p-4 space-y-4 text-sm text-fg" data-testid="hub-link" data-connected={hub.connected}>
        <div>
          <div className="font-mono break-all">{hub.url}</div>
          <div className={hub.connected ? 'text-ok' : 'text-warn'}>{hub.connected ? t('fleet.connected', { time: hub.since ? moment(hub.since) : '' }) : problem}</div>
        </div>
        {held && standby && (
          <div className="border border-line rounded p-3 space-y-2" data-testid="own-standby">
            <p className={standby.active ? '' : 'text-warn'}>{standby.active ? t('fleet.standby.activeHint', { group: standby.group }) : standbyReason(t, standby)}</p>
            {administrator && !standby.active && !alone && (
              <button className={quiet} onClick={() => setAlone(true)} disabled={busy}>
                {t('fleet.standby.runHere')}
              </button>
            )}
          </div>
        )}
        {alone && (
          <div className="border border-danger rounded p-3 space-y-2" role="alert">
            <p>{t('fleet.standby.aloneWarning')}</p>
            <div className="flex gap-2">
              <button className={`${quiet} border-danger text-danger`} onClick={runAlone} disabled={busy}>
                {t('fleet.standby.aloneSure')}
              </button>
              <button className={quiet} onClick={() => setAlone(false)}>
                {t('fleet.rollout.cancel')}
              </button>
            </div>
          </div>
        )}
        <p className="text-muted">{t('fleet.whatHubSees')}</p>
        <fieldset className="space-y-2" disabled={busy || !administrator}>
          <legend className="mb-1">{t('fleet.access.title')}</legend>
          {(['log', 'debug', 'rollout', 'standby'] as const).map((what) => (
            <label key={what} className="flex items-start gap-2">
              <input
                type="checkbox"
                className="mt-1"
                checked={allow[what]}
                onChange={(event) => {
                  if (what === 'standby' && !event.target.checked && held) return setAlone(true);
                  const access = { ...allow, [what]: event.target.checked };
                  void act(async () => onChange(await changeHubAccess(access)));
                }}
              />
              <span>
                {t(`fleet.access.${what}`)}
                <span className="block text-xs text-muted">{t(`fleet.access.${what}Hint`)}</span>
              </span>
            </label>
          ))}
        </fieldset>
        {error && <Alert>{error}</Alert>}
        {asked && held && <p className="text-xs text-warn">{t('fleet.standby.aloneWarning')}</p>}
        {administrator && (
          <button className={`${quiet} ${asked ? 'border-danger text-danger' : ''}`} onClick={leave} onBlur={() => setAsked(false)} disabled={busy}>
            {asked ? t('fleet.leaveSure') : t('fleet.leave')}
          </button>
        )}
      </div>
    );
  }
  if (!administrator) return <p className="p-4 text-sm text-muted">{t('fleet.noHub')}</p>;
  return (
    <form className="p-4 space-y-4" onSubmit={join} data-testid="hub-form">
      {untold && <p className="text-sm text-warn">{t('fleet.untold')}</p>}
      <p className="text-sm text-muted">{t('fleet.joinIntro')}</p>
      <label className="block text-sm text-fg">
        {t('fleet.hubAddress')}
        <input className={`${inputClass} mt-1`} value={url} onChange={(event) => setUrl(event.target.value)} placeholder="https://hub.example.com" autoComplete="off" spellCheck={false} />
      </label>
      <label className="block text-sm text-fg">
        {t('fleet.code')}
        <input className={`${inputClass} mt-1 font-mono uppercase`} value={code} onChange={(event) => setCode(event.target.value)} autoComplete="off" spellCheck={false} maxLength={20} />
        <span className="block mt-1 text-xs text-muted">{t('fleet.codeWhere')}</span>
      </label>
      <label className="block text-sm text-fg">
        {t('fleet.ca')}
        <textarea className={`${inputClass} mt-1 font-mono`} rows={3} value={ca} onChange={(event) => setCa(event.target.value)} placeholder="-----BEGIN CERTIFICATE-----" spellCheck={false} />
        <span className="block mt-1 text-xs text-muted">{t('fleet.caHint')}</span>
      </label>
      {error && <Alert>{error}</Alert>}
      <button type="submit" className={primary} disabled={busy || !url.trim() || !code.trim()}>
        {t('fleet.join')}
      </button>
    </form>
  );
}

/** Several servers: those this one is the hub of, and the hub of this one. */
export function FleetDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const describe = useFleetError();
  const [fleet, setFleet] = useState<Fleet | null>(null);
  const [hub, setHub] = useState<HubLink | null>(null);
  const [tab, setTab] = useState<'servers' | 'rollouts' | 'standby' | 'hub' | null>(null);
  const [error, setError] = useState('');
  const [dirty, setDirty] = useState(false);

  const load = useCallback(async () => {
    try {
      const [servers, link] = await Promise.all([fetchFleet(), fetchHub()]);
      setFleet(servers);
      setHub(link);
      setError('');
    } catch (err) {
      setError(describe(err));
    }
  }, [describe]);
  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [load]);

  // A server with a hub and no servers of its own is probably here for that.
  const open = tab ?? (hub?.url && fleet?.servers.length === 0 ? 'hub' : 'servers');
  return (
    <Dialog title={t('fleet.title')} onClose={onClose} testId="fleet-dialog" size="wide" dirty={dirty}>
      <div role="tablist" className="flex gap-2 px-4 border-b border-line">
        {(['servers', 'rollouts', 'standby', 'hub'] as const).map((id) => (
          <button key={id} type="button" role="tab" aria-selected={open === id} className={tabClass(open === id)} onClick={() => setTab(id)}>
            {t(`fleet.tab.${id}`)}
          </button>
        ))}
      </div>
      {error && (
        <div className="px-4 pt-4">
          <Alert>{error}</Alert>
        </div>
      )}
      {!fleet || !hub ? (
        !error && <Server className="m-8 mx-auto w-5 h-5 text-faint animate-pulse" aria-label={t('fleet.loading')} />
      ) : open === 'servers' ? (
        <Servers fleet={fleet} onChanged={() => void load()} />
      ) : open === 'rollouts' ? (
        fleet.logins ? <FleetRollouts servers={fleet.servers} onDirty={setDirty} /> : <p className="p-4 text-sm text-muted">{t('fleet.noLogins')}</p>
      ) : open === 'standby' ? (
        fleet.logins ? <FleetStandby servers={fleet.servers} onDirty={setDirty} /> : <p className="p-4 text-sm text-muted">{t('fleet.noLogins')}</p>
      ) : (
        <Hub hub={hub} onChange={setHub} onDirty={setDirty} />
      )}
    </Dialog>
  );
}
