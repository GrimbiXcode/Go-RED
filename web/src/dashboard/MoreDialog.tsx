import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { HOME_DASHBOARD } from '../lib/points';
import type { DashboardImport } from '../types/generated';
import { createDashboard, dashboardHref, deleteDashboard, downloadDashboard, importDashboard, openDashboard, RequestError } from './api';
import { useAsk } from './controls';
import { Dialog } from './Dialog';

/** What concerns whole dashboards: new, export, import, delete. */
export function MoreDialog({ id, name: current, changed, onDeleted, onClose }: { id: string; name: string; changed: boolean; onDeleted: () => void; onClose: () => void }) {
  const { t } = useTranslation();
  const [name, setName] = useState('');
  const [busy, setBusy] = useState(false);
  const sure = useAsk<true>();
  const [error, setError] = useState('');
  const [imported, setImported] = useState<DashboardImport | null>(null);

  const run = async (action: () => Promise<void>, invalid = t('dashboard.edit.actionFailed')) => {
    setBusy(true);
    setError('');
    try {
      await action();
    } catch (reason) {
      const status = reason instanceof RequestError ? reason.status : 0;
      setError(status === 401 || status === 403 ? t('dashboard.edit.errors.forbidden') : status === 400 || reason instanceof SyntaxError ? invalid : t('dashboard.edit.actionFailed'));
    } finally {
      setBusy(false);
    }
  };
  const create = (event: FormEvent) => {
    event.preventDefault();
    if (name.trim()) void run(async () => openDashboard((await createDashboard(name.trim())).id));
  };
  const load = (file: File) =>
    run(async () => {
      const result = await importDashboard(JSON.parse(await file.text()));
      if (result.kept.length > 0) setImported(result);
      else openDashboard(result.dashboard.id);
    }, t('dashboard.edit.badFile'));

  if (imported) {
    return (
      <Dialog title={t('dashboard.edit.imported')} onClose={onClose} testId="dashboard-more">
        <p>{t('dashboard.edit.kept')}</p>
        <ul className="db-kept" data-testid="import-kept">
          {imported.kept.map((path) => (
            <li key={path}>{path}</li>
          ))}
        </ul>
        <a href={dashboardHref(imported.dashboard.id)}>{t('dashboard.edit.openImported')}</a>
      </Dialog>
    );
  }
  return (
    <Dialog title={t('dashboard.edit.moreTitle')} onClose={onClose} testId="dashboard-more" input>
      <form className="db-row" onSubmit={create}>
        <input type="text" className="db-field" maxLength={120} aria-label={t('dashboard.edit.newName')} placeholder={t('dashboard.edit.newName')} value={name} onChange={(event) => setName(event.target.value)} />
        <button type="submit" className="db-button" disabled={busy || !name.trim()}>
          {t('dashboard.edit.create')}
        </button>
      </form>
      <div className="db-row">
        <button type="button" className="db-button" disabled={busy} onClick={() => void run(() => downloadDashboard(id))}>
          {t(changed ? 'dashboard.edit.exportPublished' : 'dashboard.edit.export')}
        </button>
        <label className="db-button db-file" aria-disabled={busy || undefined}>
          {t('dashboard.edit.import')}
          <input
            type="file"
            accept="application/json,.json"
            disabled={busy}
            onChange={(event) => {
              const file = event.target.files?.[0];
              event.target.value = '';
              if (file) void load(file);
            }}
          />
        </label>
      </div>
      {id !== HOME_DASHBOARD && (
        <div className="db-row">
          <button
            type="button"
            className="db-button db-danger"
            disabled={busy}
            data-testid="dashboard-delete"
            onClick={() => {
              if (!sure.asked) return sure.ask(true);
              sure.drop();
              void run(async () => {
                await deleteDashboard(id);
                onDeleted();
                openDashboard(HOME_DASHBOARD);
              });
            }}
          >
            {sure.asked ? t('dashboard.edit.deleteSure', { name: current }) : t('dashboard.edit.delete')}
          </button>
        </div>
      )}
      {error && <p role="alert">{error}</p>}
    </Dialog>
  );
}
