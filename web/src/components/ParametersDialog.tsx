import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, Trash2 } from 'lucide-react';
import { ApiError, applyParameters, fetchParameters, saveParameters } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { isAdministrator, useAccessStore } from '../lib/access';
import type { ConfigNodeUse, NodeContainer, Parameter, ParametersResponse, Property } from '../types/generated';
import { notify } from '../store/notificationStore';
import { SECRET_PLACEHOLDER, widgetRegistry } from './config/widgets';
import { fieldClass, smallButtonClass } from './config/types';
import { Dialog } from './Dialog';

const KINDS = ['text', 'number', 'boolean', 'secret'];
const EMPTY: Record<string, unknown> = { text: '', number: undefined, boolean: false, secret: '' };
const SECRET = { type: 'string', widget: 'credential' } as unknown as Property;
const CredentialWidget = widgetRegistry.credential;

const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft disabled:opacity-50';
const primary = 'px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-40';

interface Row extends Parameter {
  key: number;
  /** The name it is stored under, "" for a new one. */
  was: string;
}

let nextKey = 0;
const toRow = (p: Parameter): Row => ({ ...p, key: nextKey++, was: p.name });
const toParameter = ({ name, kind, value, description }: Row): Parameter => ({ name: name.trim(), kind, value, ...(description ? { description } : {}) });

type Problem = { field: 'name' | 'value'; text: string };

/** The values of this server that flows refer to by name, and which of them run or miss what. */
export function ParametersDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const mayEdit = useAccessStore(isAdministrator);
  const [saved, setSaved] = useState<ParametersResponse | null>(null);
  const [rows, setRows] = useState<Row[]>([]);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [conflict, setConflict] = useState(false);
  /** Problems of empty fields are shown once somebody tried to save. */
  const [tried, setTried] = useState(false);

  const show = useCallback((response: ParametersResponse) => {
    setSaved(response);
    setRows(response.parameters.map(toRow));
    setMessage('');
    setConflict(false);
    setTried(false);
  }, []);
  const load = useCallback(() => fetchParameters().then(show, (error) => setMessage(errorMessage(error))), [show]);
  useEffect(() => void load(), [load]);

  const dirty = saved !== null && JSON.stringify(rows.map(toParameter)) !== JSON.stringify(saved.parameters.map(toRow).map(toParameter));

  const problems = useMemo(() => {
    const out = new Map<number, Problem>();
    for (const row of rows) {
      const name = row.name.trim();
      if (!/^[A-Za-z_][A-Za-z0-9_]{0,127}$/.test(name)) out.set(row.key, { field: 'name', text: t(name === '' ? 'validation.required' : 'parameters.nameInvalid') });
      else if (/^(GR|NR)_/.test(name)) out.set(row.key, { field: 'name', text: t('parameters.nameReserved') });
      else if (rows.some((other) => other !== row && other.name.trim() === name)) out.set(row.key, { field: 'name', text: t('parameters.nameTwice') });
      else if (row.kind === 'number' && typeof row.value !== 'number') out.set(row.key, { field: 'value', text: t('validation.number') });
      else if (row.kind === 'secret' && !row.value) out.set(row.key, { field: 'value', text: t('validation.required') });
      else if (row.value === SECRET_PLACEHOLDER && row.was !== name) out.set(row.key, { field: 'value', text: t('parameters.secretAgain') });
    }
    return out;
  }, [rows, t]);

  const change = (key: number, patch: Partial<Row>) => setRows((all) => all.map((row) => (row.key === key ? { ...row, ...patch } : row)));
  const add = (name = '') => setRows((all) => [...all, { name, kind: 'text', value: '', key: nextKey++, was: '' }]);

  const save = async () => {
    setTried(true);
    if (!saved || problems.size > 0) return;
    setBusy(true);
    try {
      show(await saveParameters({ revision: saved.revision, parameters: rows.map(toParameter) }));
    } catch (error) {
      if (error instanceof ApiError && error.status === 409) setConflict(true);
      else setMessage(errorMessage(error));
    } finally {
      setBusy(false);
    }
  };

  const restart = async () => {
    setBusy(true);
    try {
      const { results } = await applyParameters();
      await load();
      const failed = results.filter((result) => result.message);
      if (failed.length > 0) {
        const name = (id: string) => nameOf(saved?.outdated.find((c) => c.id === id));
        setMessage(t('parameters.restartFailed', { list: failed.map((result) => `${name(result.flowId)}: ${result.message}`).join('; ') }));
      } else notify('success', t('parameters.restarted'));
    } catch (error) {
      setMessage(errorMessage(error));
    } finally {
      setBusy(false);
    }
  };

  const nameOf = (container?: NodeContainer) => (container?.kind === 'shared' ? t('configNodes.shared') : container?.name || container?.id || '');
  const usesOf = (uses: ConfigNodeUse[]) => uses.map((use) => nameOf(use.container)).join(', ');
  const missing = saved?.missing.filter((use) => !rows.some((row) => row.name.trim() === use.name)) ?? [];

  return (
    <Dialog
      title={t('parameters.title')}
      onClose={onClose}
      size="wide"
      dirty={dirty}
      testId="parameters-dialog"
      footer={
        mayEdit && (
          <>
            <button className={quiet} onClick={onClose}>
              {t(dirty ? 'common.cancel' : 'common.close')}
            </button>
            <button className={primary} disabled={busy || !dirty} onClick={() => void save()}>
              {t('common.save')}
            </button>
          </>
        )
      }
    >
      <div className="p-4 space-y-4 text-sm text-fg">
        <p className="text-xs text-muted">{t('parameters.intro')}</p>

        {message && (
          <p className="text-xs text-danger-text break-words" role="alert">
            {message}
          </p>
        )}
        {conflict && (
          <p className="text-xs text-danger-text" role="alert">
            {t('parameters.conflict')}{' '}
            <button className="underline" onClick={() => void load()}>
              {t('parameters.reload')}
            </button>
          </p>
        )}

        {saved && saved.outdated.length > 0 && (
          <div className="flex flex-wrap items-center gap-3 rounded border border-line bg-surface p-3" data-testid="parameters-outdated">
            <div className="flex-1 min-w-[12rem] text-xs">{t('parameters.outdated', { list: saved.outdated.map(nameOf).join(', ') })}</div>
            {mayEdit && (
              <button className={quiet} disabled={busy || dirty} onClick={() => void restart()} title={dirty ? t('parameters.saveFirst') : undefined}>
                {t('parameters.restart')}
              </button>
            )}
          </div>
        )}

        {missing.length > 0 && (
          <div className="rounded border border-line bg-surface p-3 text-xs space-y-1" data-testid="parameters-missing">
            <div>{t('parameters.missing')}</div>
            <ul className="space-y-1">
              {missing.map((use) => (
                <li key={use.name} className="flex items-center gap-2">
                  <span className="font-mono">{use.name}</span>
                  <span className="text-muted flex-1 truncate">{usesOf(use.usedIn)}</span>
                  {mayEdit && (
                    <button className="text-accent-text hover:underline shrink-0" onClick={() => add(use.name)} aria-label={t('parameters.setNamed', { name: use.name })}>
                      {t('parameters.set')}
                    </button>
                  )}
                </li>
              ))}
            </ul>
          </div>
        )}

        {rows.length === 0 && saved && <p className="text-xs text-muted">{t('parameters.none')}</p>}
        <ul className="space-y-3">
          {rows.map((row) => {
            const id = `parameter-${row.key}`;
            const label = row.name || t('parameters.fresh');
            const empty = row.name === '' || row.value === '' || row.value === undefined;
            const problem = tried || !empty ? problems.get(row.key) : undefined;
            const uses = saved?.uses.find((use) => use.name === row.was)?.usedIn ?? [];
            const nameError = problem?.field === 'name' ? problem.text : undefined;
            const valueError = problem?.field === 'value' ? problem.text : undefined;
            return (
              <li key={row.key} className="rounded border border-line p-3" data-testid="parameter-row">
                <fieldset disabled={!mayEdit} className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_7rem_minmax(0,1.4fr)_auto] items-start">
                  <input
                    className={`${fieldClass(nameError)} font-mono`}
                    value={row.name}
                    placeholder={t('parameters.name')}
                    aria-label={t('parameters.name')}
                    autoComplete="off"
                    spellCheck={false}
                    autoFocus={row.was === '' && row.name === ''}
                    onChange={(event) => change(row.key, { name: event.target.value })}
                  />
                  <select
                    className={fieldClass()}
                    value={row.kind}
                    aria-label={t('parameters.kindOf', { name: label })}
                    onChange={(event) => change(row.key, { kind: event.target.value, value: EMPTY[event.target.value] })}
                  >
                    {KINDS.map((kind) => (
                      <option key={kind} value={kind}>
                        {t(`parameters.kinds.${kind}`)}
                      </option>
                    ))}
                  </select>
                  <div aria-label={t('parameters.valueOf', { name: label })} role="group">
                    <label className="sr-only" htmlFor={id}>
                      {t('parameters.valueOf', { name: label })}
                    </label>
                    {row.kind === 'secret' ? (
                      <CredentialWidget id={id} property={SECRET} value={row.value} onChange={(value) => change(row.key, { value })} setInvalid={() => undefined} error={valueError} context={{ flow: null, nodeTypes: [] }} />
                    ) : row.kind === 'boolean' ? (
                      <select id={id} className={fieldClass()} value={String(row.value === true)} onChange={(event) => change(row.key, { value: event.target.value === 'true' })}>
                        <option value="true">{t('widgets.true')}</option>
                        <option value="false">{t('widgets.false')}</option>
                      </select>
                    ) : (
                      <input
                        id={id}
                        className={fieldClass(valueError)}
                        type={row.kind === 'number' ? 'number' : 'text'}
                        step="any"
                        value={row.value === undefined || row.value === null ? '' : String(row.value)}
                        placeholder={t('parameters.value')}
                        onChange={(event) => change(row.key, { value: row.kind === 'text' ? event.target.value : event.target.value === '' ? undefined : Number(event.target.value) })}
                      />
                    )}
                  </div>
                  <button type="button" className={smallButtonClass} onClick={() => setRows((all) => all.filter((other) => other.key !== row.key))} aria-label={t('parameters.remove', { name: label })}>
                    <Trash2 className="w-3.5 h-3.5" aria-hidden="true" />
                  </button>
                  <input
                    className={`${fieldClass()} sm:col-span-3`}
                    value={row.description ?? ''}
                    maxLength={500}
                    placeholder={t('parameters.description')}
                    aria-label={t('parameters.descriptionOf', { name: label })}
                    onChange={(event) => change(row.key, { description: event.target.value })}
                  />
                </fieldset>
                {problem && <div className="mt-1 text-2xs text-danger-text">{problem.text}</div>}
                {row.was !== '' && <div className="mt-1 text-2xs text-muted">{uses.length > 0 ? t('parameters.usedIn', { list: usesOf(uses) }) : t('parameters.unused')}</div>}
              </li>
            );
          })}
        </ul>
        {mayEdit && saved && (
          <button className="flex items-center gap-1 text-xs text-accent-text hover:underline" onClick={() => add()}>
            <Plus className="w-3.5 h-3.5" aria-hidden="true" />
            {t('parameters.add')}
          </button>
        )}
      </div>
    </Dialog>
  );
}
