import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError, exportAudit, fetchAudit, type AuditFilter } from '../utils/api';
import { auditDetails, groupAudit, type AuditRow } from '../lib/audit';
import { errorMessage } from '../utils/errors';
import type { AuditEntry } from '../types/generated';
import { inputClass } from './config/types';
import { Dialog } from './Dialog';

const KINDS = ['flow', 'subflow', 'message', 'point', 'dashboard', 'project', 'library', 'parameter', 'fleet', 'context', 'access', 'server', 'audit'];
const PERIODS = { day: 1, week: 7, month: 30 } as const;
const RESULTS = ['ok', 'failed', 'denied'];

const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft disabled:opacity-50';

function Choice({ label, value, onChange, children }: { label: string; value: string; onChange: (value: string) => void; children: ReactNode }) {
  return (
    <label className="block text-xs text-muted">
      {label}
      <select className={`${inputClass} mt-1`} value={value} onChange={(event) => onChange(event.target.value)}>
        {children}
      </select>
    </label>
  );
}

function Row({ row }: { row: AuditRow }) {
  const { t, i18n } = useTranslation();
  const { entry, count, since } = row;
  const time = (value: string, style: Intl.DateTimeFormatOptions) => new Date(value).toLocaleString(i18n.language, style);
  const lines = auditDetails(entry, t);
  const who = entry.via === 'server' ? t('audit.server') : entry.user || t('audit.nobody');
  return (
    <li className="px-3 py-2 text-sm text-fg" data-testid="audit-entry">
      <div className="flex items-baseline gap-3">
        <div className="flex-1 min-w-0 break-words">
          <span className="font-medium">{who}</span>
          <span className="text-muted"> · </span>
          {t(`audit.action.${entry.action}`, { defaultValue: entry.action })}
          {(entry.name || entry.target) && (
            <span className="font-medium" title={entry.target}>
              {' '}
              {entry.name || entry.target}
            </span>
          )}
          {entry.result !== 'ok' && <span className="ml-2 text-xs font-medium text-danger">{t(`audit.results.${entry.result}`, { defaultValue: entry.result })}</span>}
        </div>
        <time className="text-xs text-muted shrink-0" dateTime={entry.time} title={`${t(`audit.via.${entry.via}`, { defaultValue: entry.via })}${entry.address ? ` ${t('audit.from', { address: entry.address })}` : ''}`}>
          {count > 1 && `${time(since, { timeStyle: 'short' })} – `}
          {time(entry.time, { dateStyle: 'medium', timeStyle: count > 1 ? 'short' : 'medium' })}
        </time>
      </div>
      {(count > 1 || lines.length > 0) && (
        <div className="mt-0.5 text-xs text-muted break-words">{[...(count > 1 ? [t('audit.saves', { count })] : []), ...lines].join(' · ')}</div>
      )}
    </li>
  );
}

/** Who did what: the audit log, with filters and an export. */
export function AuditDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const [user, setUser] = useState('');
  const [kind, setKind] = useState('');
  const [period, setPeriod] = useState<'' | keyof typeof PERIODS>('');
  const [result, setResult] = useState('');
  const [entries, setEntries] = useState<AuditEntry[] | null>(null);
  const [users, setUsers] = useState<string[]>([]);
  const [more, setMore] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const latest = useRef(0);

  const filter = useMemo<AuditFilter>(
    () => ({ user, kind, result, from: period ? new Date(Date.now() - PERIODS[period] * 24 * 60 * 60 * 1000).toISOString() : '' }),
    [user, kind, period, result]
  );

  const failed = useCallback((err: unknown) => setError(err instanceof ApiError && err.status === 403 ? t('audit.forbidden') : errorMessage(err)), [t]);

  const load = useCallback(
    async (before?: AuditEntry[]) => {
      const request = ++latest.current;
      setBusy(true);
      try {
        const page = await fetchAudit({ ...filter, before: before?.[before.length - 1]?.id });
        if (request !== latest.current) return; // another filter was chosen meanwhile
        setEntries([...(before ?? []), ...page.entries]);
        setUsers(page.users ?? []);
        setMore(page.more);
        setError('');
      } catch (err) {
        if (request === latest.current) failed(err);
      } finally {
        if (request === latest.current) setBusy(false);
      }
    },
    [filter, failed]
  );
  useEffect(() => void load(), [load]);

  const rows = useMemo(() => groupAudit(entries ?? []), [entries]);

  return (
    <Dialog
      title={t('audit.title')}
      onClose={onClose}
      testId="audit-dialog"
      size="wide"
      footer={
        <button className={quiet} disabled={!entries} onClick={() => void exportAudit(filter).catch(failed)}>
          {t('audit.export')}
        </button>
      }
    >
      <div className="p-4 space-y-4">
        <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
          <Choice label={t('audit.user')} value={user} onChange={setUser}>
            <option value="">{t('audit.everybody')}</option>
            {users.map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </Choice>
          <Choice label={t('audit.kind')} value={kind} onChange={setKind}>
            <option value="">{t('audit.kinds.all')}</option>
            {KINDS.map((k) => (
              <option key={k} value={k}>
                {t(`audit.kinds.${k}`)}
              </option>
            ))}
          </Choice>
          <Choice label={t('audit.period')} value={period} onChange={(value) => setPeriod(value as typeof period)}>
            <option value="">{t('audit.periods.all')}</option>
            {Object.keys(PERIODS).map((p) => (
              <option key={p} value={p}>
                {t(`audit.periods.${p}`)}
              </option>
            ))}
          </Choice>
          <Choice label={t('audit.result')} value={result} onChange={setResult}>
            <option value="">{t('audit.results.all')}</option>
            {RESULTS.map((r) => (
              <option key={r} value={r}>
                {t(`audit.results.${r}`)}
              </option>
            ))}
          </Choice>
        </div>
        {error && (
          <p className="text-sm text-danger" role="alert">
            {error}
          </p>
        )}
        {entries && rows.length === 0 && !error && <p className="text-sm text-muted">{t('audit.empty')}</p>}
        {rows.length > 0 && (
          <ul className="divide-y divide-line border border-line rounded">
            {rows.map((row) => (
              <Row key={row.entry.id} row={row} />
            ))}
          </ul>
        )}
        {more && (
          <button className={quiet} disabled={busy} onClick={() => void load(entries ?? [])}>
            {t('audit.more')}
          </button>
        )}
      </div>
    </Dialog>
  );
}
