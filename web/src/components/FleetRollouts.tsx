import { useCallback, useEffect, useMemo, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { ApiError, createRollout, fetchFlows, fetchRollouts, fetchVersion, fetchVersions, rolloutAction } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { isAdministrator, useAccessStore } from '../lib/access';
import { matchesServer, parseStages } from '../lib/fleet';
import type { FleetServer, ProjectVersion, Rollout, Rollouts, RolloutTarget } from '../types/generated';
import { inputClass } from './config/types';

const primary = 'px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed';
const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft disabled:opacity-50 disabled:cursor-not-allowed';

const REFRESH_MS = 3000;
const ERRORS = ['targets', 'stages', 'large', 'busy', 'action', 'same', 'names', 'empty'];
/** What cannot be taken back with one more click. */
const ASK = ['undo', 'end'];

/** Red where something is wrong, not where somebody wanted it. */
function tone(state: string, reason?: string) {
  if (['refused', 'stuck', 'stopped'].includes(state) || (state === 'undone' && reason && reason !== 'asked')) return 'text-danger';
  if (state === 'done') return 'text-ok';
  return ['paused', 'undoing'].includes(state) ? 'text-warn' : 'text-muted';
}

function useRolloutError() {
  const { t } = useTranslation();
  return useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.code && ERRORS.includes(err.code)) return t(`fleet.rollout.error.${err.code}`);
      if (err instanceof ApiError && err.status === 403) return t('fleet.forbidden');
      return errorMessage(err);
    },
    [t],
  );
}

function Target({ target, server, waits }: { target: RolloutTarget; server?: FleetServer; waits: boolean }) {
  const { t } = useTranslation();
  const facts = [t(`fleet.rollout.target.${target.state}`, { defaultValue: target.state })];
  if (target.reason) facts.push(t(`fleet.rollout.reason.${target.reason}`, { defaultValue: target.reason }));
  if (target.text) facts.push(target.text);
  // Why nothing happens on a server that is next.
  if (waits && target.state === 'waiting' && server) {
    if (!server.online) facts.push(t('fleet.rollout.isOffline'));
    else if (!server.status?.allow.rollout) facts.push(t('fleet.rollout.notAllowed'));
  }
  return (
    <li className="flex gap-3" data-testid="rollout-target" data-state={target.state}>
      <span className="w-1/3 truncate shrink-0" title={target.name}>
        {target.name}
      </span>
      <span className={`flex-1 min-w-0 break-words ${tone(target.state, target.reason)}`}>{facts.join(' · ')}</span>
    </li>
  );
}

function Card({ rollout, servers, onChanged, onError }: { rollout: Rollout; servers: FleetServer[]; onChanged: (rollout: Rollout) => void; onError: (text: string) => void }) {
  const { t, i18n } = useTranslation();
  const administrator = useAccessStore(isAdministrator);
  const describe = useRolloutError();
  const over = ['done', 'undone', 'ended'].includes(rollout.state);
  // One that ends while somebody watches stays open.
  const [open, setOpen] = useState(!over);
  const [asked, setAsked] = useState('');
  const [busy, setBusy] = useState(false);
  const moment = (value: string) => new Date(value).toLocaleString(i18n.language, { dateStyle: 'medium', timeStyle: 'short' });

  const act = async (action: string) => {
    if (ASK.includes(action) && asked !== action) return setAsked(action);
    setAsked('');
    setBusy(true);
    onError('');
    try {
      onChanged(await rolloutAction(rollout.id, action));
    } catch (err) {
      onError(describe(err));
    }
    setBusy(false);
  };

  const all = rollout.targets.filter((x) => x.state !== 'skipped' && x.state !== 'gone').length;
  const progress = [t('fleet.rollout.progress', { done: rollout.targets.filter((x) => x.state === 'done').length, all })];
  if (rollout.state === 'running' && rollout.goal < all) progress.push(t('fleet.rollout.goal', { stage: rollout.stage + 1, count: rollout.goal }));
  return (
    <li className="px-3 py-2 text-sm text-fg" data-testid="rollout" data-state={rollout.state}>
      <div className="flex items-start gap-3">
        <button className="mt-0.5 text-muted hover:text-fg" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={t('fleet.details', { name: rollout.name })}>
          {open ? <ChevronDown className="w-4 h-4" aria-hidden="true" /> : <ChevronRight className="w-4 h-4" aria-hidden="true" />}
        </button>
        <div className="flex-1 min-w-0">
          <div className="flex flex-wrap items-center gap-x-3">
            <span className="font-medium break-words min-w-0">{rollout.name}</span>
            <span className={`text-xs ${tone(rollout.state)}`}>{t(`fleet.rollout.state.${rollout.state}`, { defaultValue: rollout.state })}</span>
          </div>
          <div className="text-xs text-muted">{[moment(rollout.created), rollout.by, ...progress].filter(Boolean).join(' · ')}</div>
          {open && (
            <div className="mt-2 space-y-2 text-xs">
              <p className="text-muted">{t('fleet.rollout.flowsOf', { names: rollout.flows.map((f) => f.name || f.id).join(', ') })}</p>
              {rollout.version && <p className="text-muted">{t('fleet.rollout.ofVersion', { version: rollout.version.slice(0, 7) })}</p>}
              {rollout.approvedBy && <p className="text-muted">{t('fleet.rollout.approvedBy', { user: rollout.approvedBy })}</p>}
              {rollout.secrets.length > 0 && <p className="text-warn">{t('fleet.rollout.secrets', { names: rollout.secrets.join(', ') })}</p>}
              <ul className="space-y-0.5">
                {rollout.targets.map((target) => (
                  <Target key={target.id} target={target} server={servers.find((s) => s.id === target.id)} waits={rollout.state === 'running'} />
                ))}
              </ul>
              {administrator && rollout.actions.length > 0 && (
                <div className="flex flex-wrap gap-2">
                  {rollout.actions.map((action, i) => (
                    <button key={action} className={asked === action ? `${quiet} border-danger text-danger` : i === 0 && !over && !ASK.includes(action) && action !== 'stop' ? primary : quiet} disabled={busy} onClick={() => void act(action)} onBlur={() => setAsked('')}>
                      {asked === action ? t(`fleet.rollout.sure.${action}`) : t(`fleet.rollout.action.${action}`)}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </li>
  );
}

function Choice({ label, hint, checked, onChange }: { label: ReactNode; hint?: string; checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <label className="flex items-start gap-2">
      <input type="checkbox" className="mt-1" checked={checked} onChange={(event) => onChange(event.target.checked)} />
      <span className="min-w-0 break-words">
        {label}
        {hint && <span className="block text-xs text-muted">{hint}</span>}
      </span>
    </label>
  );
}

const toggle = (list: string[], id: string, on: boolean) => (on ? [...list, id] : list.filter((x) => x !== id));

function Form({ servers, approval, onMade, onCancel }: { servers: FleetServer[]; approval: boolean; onMade: (rollout: Rollout) => void; onCancel: () => void }) {
  const { t } = useTranslation();
  const describe = useRolloutError();
  const [name, setName] = useState('');
  const [version, setVersion] = useState('');
  const [versions, setVersions] = useState<ProjectVersion[]>([]);
  const [available, setAvailable] = useState<{ id: string; name: string }[] | null>(null);
  const [flows, setFlows] = useState<string[]>([]);
  const [query, setQuery] = useState('');
  const [chosen, setChosen] = useState<string[]>([]);
  const [stages, setStages] = useState('1, 10 %');
  const [minutes, setMinutes] = useState('10');
  const [maxErrors, setMaxErrors] = useState('10');
  const [pause, setPause] = useState(false);
  const [undoAll, setUndoAll] = useState(false);
  const [overwrite, setOverwrite] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    // Without a project there are only the drafts.
    fetchVersions().then(setVersions, () => setVersions([]));
  }, []);
  useEffect(() => {
    let current = true;
    setAvailable(null);
    const load = version ? fetchVersion(version).then((content) => content.flows) : fetchFlows();
    load.then(
      (list) => {
        if (!current) return;
        const found = list.filter((f) => f.id !== '_shared').map((f) => ({ id: f.id, name: f.name || f.id }));
        setAvailable(found);
        setFlows((ids) => ids.filter((id) => found.some((f) => f.id === id)));
      },
      (err) => current && setError(describe(err)),
    );
    return () => {
      current = false;
    };
  }, [version, describe]);

  const shown = useMemo(() => servers.filter((s) => matchesServer(s, query)), [servers, query]);
  const plan = parseStages(stages);
  const number = (text: string) => (/^\d+$/.test(text.trim()) ? Number(text) : NaN);
  const errors = maxErrors.trim() ? number(maxErrors) : -1;
  const ready = !!name.trim() && flows.length > 0 && chosen.length > 0 && !!plan && !Number.isNaN(number(minutes)) && !Number.isNaN(errors);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready || !plan) return;
    setBusy(true);
    setError('');
    try {
      // The order of the servers in the list is that of the rollout.
      const order = servers.map((s) => s.id).filter((id) => chosen.includes(id));
      onMade(await createRollout({ name: name.trim(), flows, servers: order, version: version || undefined, stages: plan, minutes: number(minutes), maxErrors: errors, pause, undoAll, overwrite }));
    } catch (err) {
      setError(describe(err));
      setBusy(false);
    }
  };

  return (
    <form className="space-y-4 text-sm text-fg" onSubmit={(event) => void submit(event)} data-testid="rollout-form">
      <label className="block">
        {t('fleet.rollout.name')}
        <input className={`${inputClass} mt-1`} value={name} maxLength={100} onChange={(event) => setName(event.target.value)} placeholder={t('fleet.rollout.nameExample')} autoComplete="off" />
      </label>
      {versions.length > 0 && (
        <label className="block">
          {t('fleet.rollout.source')}
          <select className={`${inputClass} mt-1`} value={version} onChange={(event) => setVersion(event.target.value)}>
            <option value="">{t('fleet.rollout.drafts')}</option>
            {versions.map((v) => (
              <option key={v.hash} value={v.hash}>{`${v.message} (${v.hash.slice(0, 7)})`}</option>
            ))}
          </select>
        </label>
      )}
      <fieldset>
        <legend className="mb-1">{t('fleet.rollout.flows')}</legend>
        <div className="max-h-40 overflow-y-auto border border-line rounded p-2 space-y-1">
          {available?.map((flow) => <Choice key={flow.id} label={flow.name} checked={flows.includes(flow.id)} onChange={(on) => setFlows(toggle(flows, flow.id, on))} />)}
          {available?.length === 0 && <p className="text-muted">{t('fleet.rollout.noFlows')}</p>}
        </div>
        <p className="mt-1 text-xs text-muted">{t('fleet.rollout.flowsHint')}</p>
      </fieldset>
      <fieldset>
        <legend className="mb-1">{t('fleet.rollout.servers')}</legend>
        <div className="flex items-center gap-3 mb-2">
          <input type="search" className={inputClass} value={query} onChange={(event) => setQuery(event.target.value)} placeholder={t('fleet.search')} aria-label={t('fleet.search')} />
          <button type="button" className={`${quiet} whitespace-nowrap`} onClick={() => setChosen([...new Set([...chosen, ...shown.map((s) => s.id)])])}>
            {t('fleet.rollout.selectAll')}
          </button>
          <span className="text-xs text-muted whitespace-nowrap">{t('fleet.rollout.selected', { count: chosen.length })}</span>
        </div>
        <div className="max-h-48 overflow-y-auto border border-line rounded p-2 space-y-1">
          {shown.map((server) => (
            <Choice
              key={server.id}
              label={server.name || server.id}
              hint={!server.online ? t('fleet.rollout.isOffline') : !server.status?.allow.rollout ? t('fleet.rollout.notAllowed') : undefined}
              checked={chosen.includes(server.id)}
              onChange={(on) => setChosen(toggle(chosen, server.id, on))}
            />
          ))}
          {shown.length === 0 && <p className="text-muted">{t('fleet.noMatch')}</p>}
        </div>
      </fieldset>
      <label className="block">
        {t('fleet.rollout.stages')}
        <input className={`${inputClass} mt-1`} value={stages} onChange={(event) => setStages(event.target.value)} aria-invalid={!plan} autoComplete="off" />
        <span className={`block mt-1 text-xs ${plan ? 'text-muted' : 'text-danger'}`}>{t(plan ? 'fleet.rollout.stagesHint' : 'fleet.rollout.error.stages')}</span>
      </label>
      <div className="grid grid-cols-2 gap-4">
        <label className="block">
          {t('fleet.rollout.minutes')}
          <input className={`${inputClass} mt-1`} inputMode="numeric" value={minutes} onChange={(event) => setMinutes(event.target.value)} />
          <span className="block mt-1 text-xs text-muted">{t('fleet.rollout.minutesHint')}</span>
        </label>
        <label className="block">
          {t('fleet.rollout.maxErrors')}
          <input className={`${inputClass} mt-1`} inputMode="numeric" value={maxErrors} onChange={(event) => setMaxErrors(event.target.value)} />
          <span className="block mt-1 text-xs text-muted">{t('fleet.rollout.maxErrorsHint')}</span>
        </label>
      </div>
      <div className="space-y-2">
        <Choice label={t('fleet.rollout.pause')} checked={pause} onChange={setPause} />
        <Choice label={t('fleet.rollout.undoAll')} hint={t('fleet.rollout.undoAllHint')} checked={undoAll} onChange={setUndoAll} />
        <Choice label={t('fleet.rollout.overwrite')} hint={t('fleet.rollout.overwriteHint')} checked={overwrite} onChange={setOverwrite} />
      </div>
      {approval && <p className="text-muted">{t('fleet.rollout.needsApproval')}</p>}
      {error && (
        <p className="text-danger" role="alert">
          {error}
        </p>
      )}
      <div className="flex gap-2">
        <button type="submit" className={primary} disabled={busy || !ready}>
          {t(approval ? 'fleet.rollout.submit' : 'fleet.rollout.start')}
        </button>
        <button type="button" className={quiet} onClick={onCancel}>
          {t('fleet.rollout.cancel')}
        </button>
      </div>
    </form>
  );
}

/** Flows on their way to the servers of the fleet. */
export function FleetRollouts({ servers, onDirty }: { servers: FleetServer[]; onDirty: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const administrator = useAccessStore(isAdministrator);
  const describe = useRolloutError();
  const [answer, setAnswer] = useState<Rollouts | null>(null);
  const [making, setMaking] = useState(false);
  const [error, setError] = useState('');

  const load = useCallback(async () => {
    try {
      setAnswer(await fetchRollouts());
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

  const changed = (rollout: Rollout) => setAnswer((now) => now && { ...now, rollouts: now.rollouts.map((r) => (r.id === rollout.id ? rollout : r)) });
  if (making) {
    return (
      <div className="p-4">
        <Form
          servers={servers}
          approval={!!answer?.approval}
          onCancel={() => setMaking(false)}
          onMade={() => {
            setMaking(false);
            void load();
          }}
        />
      </div>
    );
  }
  return (
    <div className="p-4 space-y-4">
      <p className="text-sm text-muted">{t('fleet.rollout.intro')}</p>
      {error && (
        <p className="text-sm text-danger" role="alert">
          {error}
        </p>
      )}
      {administrator && (
        <button className={primary} onClick={() => setMaking(true)} disabled={servers.length === 0}>
          {t('fleet.rollout.create')}
        </button>
      )}
      {answer && answer.rollouts.length > 0 && (
        <ul className="divide-y divide-line border border-line rounded">
          {answer.rollouts.map((rollout) => (
            <Card key={rollout.id} rollout={rollout} servers={servers} onChanged={changed} onError={setError} />
          ))}
        </ul>
      )}
      {answer?.rollouts.length === 0 && <p className="text-sm text-muted">{t(servers.length === 0 ? 'fleet.rollout.noServers' : 'fleet.rollout.none')}</p>}
    </div>
  );
}
