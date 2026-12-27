import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError, createStandbyGroup, deleteStandbyGroup, fetchStandbyGroups, switchStandby } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { isAdministrator, useAccessStore } from '../lib/access';
import { standbyDifferences } from '../lib/fleet';
import type { FleetServer, StandbyGroup } from '../types/generated';
import { inputClass } from './config/types';

const primary = 'px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed';
const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft disabled:opacity-50 disabled:cursor-not-allowed';

const REFRESH_MS = 3000;
const MAX_SERVERS = 5;
const ERRORS = ['name', 'size', 'seconds', 'taken', 'notallowed', 'notready', 'groups'];

function useStandbyError() {
  const { t } = useTranslation();
  return useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.code && ERRORS.includes(err.code)) return t(`fleet.standby.error.${err.code}`);
      if (err instanceof ApiError && err.status === 403) return t('fleet.forbidden');
      return errorMessage(err);
    },
    [t],
  );
}

const nameOf = (servers: FleetServer[], id: string) => servers.find((server) => server.id === id)?.name || id;

function Card({ group, servers, onChanged, onError }: { group: StandbyGroup; servers: FleetServer[]; onChanged: () => void; onError: (text: string) => void }) {
  const { t, i18n } = useTranslation();
  const administrator = useAccessStore(isAdministrator);
  const describe = useStandbyError();
  const [asked, setAsked] = useState('');
  const [busy, setBusy] = useState(false);
  const active = group.lost ? '' : (group.holder ?? '');
  const different = standbyDifferences(group, servers);

  const act = async (what: string, run: () => Promise<unknown>) => {
    if (asked !== what) return setAsked(what);
    setAsked('');
    setBusy(true);
    onError('');
    try {
      await run();
      onChanged();
    } catch (err) {
      onError(describe(err));
    }
    setBusy(false);
  };

  const warnings: string[] = [];
  if (group.alone) warnings.push(t('fleet.standby.alone', { name: nameOf(servers, group.alone) }));
  else if (!active) warnings.push(t('fleet.standby.none'));
  if (different.length > 0) warnings.push(t('fleet.standby.different', { flows: different.join(', ') }));

  return (
    <li className="border border-line rounded p-3 space-y-2 text-sm text-fg" data-testid="standby-group">
      <div className="flex items-start gap-3">
        <div className="flex-1 min-w-0">
          <div className="font-medium break-words">{group.name}</div>
          <div className="text-xs text-muted">{t('fleet.standby.times', { seconds: group.seconds, takeover: group.takeover })}</div>
        </div>
        {administrator && (
          <button className={`${quiet} ${asked === 'delete' ? 'border-danger text-danger' : ''}`} disabled={busy} onClick={() => void act('delete', () => deleteStandbyGroup(group.id))} onBlur={() => setAsked('')}>
            {asked === 'delete' ? t('fleet.standby.deleteSure') : t('fleet.standby.delete')}
          </button>
        )}
      </div>
      {asked === 'delete' && <p className="text-xs text-warn">{t('fleet.standby.deleteHint')}</p>}
      {warnings.map((text) => (
        <p key={text} className="text-xs text-warn break-words">
          {text}
        </p>
      ))}
      <ul className="divide-y divide-line">
        {group.servers.map((id) => {
          const server = servers.find((s) => s.id === id);
          const state = id === active ? 'active' : id === group.wanted ? 'wanted' : !server?.online ? 'offline' : 'reserve';
          const name = nameOf(servers, id);
          return (
            <li key={id} className="flex items-center gap-3 py-1.5" data-testid="standby-member" data-state={state}>
              <span className="flex-1 min-w-0 truncate" title={name}>
                {name}
              </span>
              <span className={`text-xs ${state === 'active' ? 'text-ok' : state === 'offline' ? 'text-danger' : 'text-muted'}`}>
                {t(`fleet.standby.state.${state}`, { time: group.since ? new Date(group.since).toLocaleString(i18n.language, { dateStyle: 'medium', timeStyle: 'short' }) : '' })}
              </span>
              {administrator && state === 'reserve' && (
                <button
                  className={`${quiet} ${asked === id ? 'border-warn text-warn' : ''}`}
                  disabled={busy}
                  onClick={() => void act(id, () => switchStandby(group.id, id))}
                  onBlur={() => setAsked('')}
                  aria-label={asked === id ? undefined : t('fleet.standby.switchName', { name })}
                >
                  {asked === id ? t('fleet.standby.switchSure') : t('fleet.standby.switch')}
                </button>
              )}
            </li>
          );
        })}
      </ul>
    </li>
  );
}

function Form({ servers, taken, onDone, onCancel }: { servers: FleetServer[]; taken: string[]; onDone: () => void; onCancel: () => void }) {
  const { t } = useTranslation();
  const describe = useStandbyError();
  const [name, setName] = useState('');
  const [chosen, setChosen] = useState<string[]>([]);
  const [active, setActive] = useState('');
  const [seconds, setSeconds] = useState('30');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const first = chosen.includes(active) ? active : (chosen[0] ?? '');
  const time = Number(seconds);
  const valid = !!name.trim() && chosen.length >= 2 && chosen.length <= MAX_SERVERS && Number.isInteger(time) && time >= 10 && time <= 3600;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError('');
    try {
      await createStandbyGroup({ name: name.trim(), servers: chosen, active: first, seconds: time });
      onDone();
    } catch (err) {
      setError(describe(err));
      setBusy(false);
    }
  };
  /** Why a server cannot be chosen. */
  const obstacle = (server: FleetServer) => {
    if (taken.includes(server.id)) return t('fleet.standby.inGroup');
    if (!server.online) return t('fleet.standby.isOffline');
    return server.status?.allow.standby ? '' : t('fleet.standby.notAllowed');
  };

  return (
    <form className="border border-line rounded p-3 space-y-4" onSubmit={(event) => void submit(event)} data-testid="standby-form">
      <label className="block text-sm text-fg">
        {t('fleet.standby.name')}
        <input className={`${inputClass} mt-1`} value={name} maxLength={100} onChange={(event) => setName(event.target.value)} autoComplete="off" />
      </label>
      <fieldset className="text-sm text-fg">
        <legend className="mb-1">{t('fleet.standby.servers')}</legend>
        <ul className="border border-line rounded divide-y divide-line max-h-60 overflow-auto">
          {servers.map((server) => {
            const why = obstacle(server);
            const label = server.name || server.id;
            return (
              <li key={server.id} className="px-3 py-1.5">
                <label className="flex items-start gap-2">
                  <input
                    type="checkbox"
                    className="mt-1"
                    disabled={!!why}
                    checked={chosen.includes(server.id)}
                    onChange={(event) => setChosen(event.target.checked ? [...chosen, server.id] : chosen.filter((id) => id !== server.id))}
                  />
                  <span className={why ? 'text-muted' : ''}>
                    {label}
                    {why && <span className="block text-xs">{why}</span>}
                  </span>
                </label>
              </li>
            );
          })}
        </ul>
        <p className="mt-1 text-xs text-muted">{t('fleet.standby.serversHint')}</p>
      </fieldset>
      <div className="grid sm:grid-cols-2 gap-4">
        <label className="block text-sm text-fg">
          {t('fleet.standby.first')}
          <select className={`${inputClass} mt-1`} value={first} onChange={(event) => setActive(event.target.value)} disabled={chosen.length === 0}>
            {chosen.map((id) => (
              <option key={id} value={id}>
                {nameOf(servers, id)}
              </option>
            ))}
          </select>
          <span className="block mt-1 text-xs text-muted">{t('fleet.standby.firstHint')}</span>
        </label>
        <label className="block text-sm text-fg">
          {t('fleet.standby.seconds')}
          <input className={`${inputClass} mt-1`} inputMode="numeric" value={seconds} onChange={(event) => setSeconds(event.target.value)} />
          <span className="block mt-1 text-xs text-muted">{t('fleet.standby.secondsHint')}</span>
        </label>
      </div>
      {error && (
        <p className="text-sm text-danger" role="alert">
          {error}
        </p>
      )}
      <div className="flex gap-2">
        <button type="submit" className={primary} disabled={busy || !valid}>
          {t('fleet.standby.submit')}
        </button>
        <button type="button" className={quiet} onClick={onCancel}>
          {t('fleet.rollout.cancel')}
        </button>
      </div>
    </form>
  );
}

/** Servers of the fleet of which only one runs its flows, so that another one can take over. */
export function FleetStandby({ servers, onDirty }: { servers: FleetServer[]; onDirty: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const administrator = useAccessStore(isAdministrator);
  const describe = useStandbyError();
  const [groups, setGroups] = useState<StandbyGroup[] | null>(null);
  const [making, setMaking] = useState(false);
  const [error, setError] = useState('');

  const load = useCallback(async () => {
    try {
      setGroups((await fetchStandbyGroups()).groups);
    } catch (err) {
      setError(describe(err));
    }
  }, [describe]);
  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [load]);
  useEffect(() => {
    onDirty(making);
    return () => onDirty(false);
  }, [making, onDirty]);

  return (
    <div className="p-4 space-y-4">
      <p className="text-sm text-muted">{t('fleet.standby.intro')}</p>
      {error && (
        <p className="text-sm text-danger" role="alert">
          {error}
        </p>
      )}
      {groups && groups.length > 0 && (
        <ul className="space-y-3">
          {groups.map((group) => (
            <Card key={group.id} group={group} servers={servers} onChanged={() => void load()} onError={setError} />
          ))}
        </ul>
      )}
      {groups?.length === 0 && !making && <p className="text-sm text-muted">{t('fleet.standby.empty')}</p>}
      {making ? (
        <Form
          servers={servers}
          taken={(groups ?? []).flatMap((group) => group.servers)}
          onCancel={() => setMaking(false)}
          onDone={() => {
            setMaking(false);
            void load();
          }}
        />
      ) : (
        administrator &&
        groups &&
        (servers.length < 2 ? (
          <p className="text-sm text-muted">{t('fleet.standby.tooFew')}</p>
        ) : (
          <button className={primary} onClick={() => setMaking(true)}>
            {t('fleet.standby.create')}
          </button>
        ))
      )}
    </div>
  );
}
