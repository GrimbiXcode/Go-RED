import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { MonitorSmartphone } from 'lucide-react';
import { ApiError, approveDevice, fetchDashboards, fetchDevices, revokeDevice, updateDevice } from '../utils/api';
import { HOME_DASHBOARD } from '../lib/points';
import { errorMessage } from '../utils/errors';
import type { DashboardRight, DashboardSummary, Device } from '../types/generated';
import { inputClass } from './config/types';
import { Dialog } from './Dialog';

type Right = 'none' | 'view' | 'operate';

const primary = 'px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed';
const quiet = 'px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft';

const rightsOf = (list: DashboardRight[]): Record<string, Right> => Object.fromEntries(list.map((d) => [d.id, d.operate ? 'operate' : 'view']));

function useDashboardName() {
  const { t } = useTranslation();
  return (d: { id: string; name?: string }) => d.name || (d.id === HOME_DASHBOARD ? t('pointsPanel.home') : d.id);
}

/** Name and rights of a device; a new one also needs the code it shows. */
function DeviceForm({ device, dashboards, onDirty, onSaved, onCancel }: { device: Device | null; dashboards: DashboardSummary[]; onDirty: (dirty: boolean) => void; onSaved: () => void; onCancel: () => void }) {
  const { t } = useTranslation();
  const dashboardName = useDashboardName();
  const [initialRights] = useState<Record<string, Right>>(() => (device ? rightsOf(device.dashboards) : dashboards.length > 0 ? { [dashboards[0].id]: 'view' } : {}));
  const [code, setCode] = useState('');
  const [name, setName] = useState(device?.name ?? '');
  const [rights, setRights] = useState<Record<string, Right>>(() => initialRights);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const chosen = dashboards.filter((d) => (rights[d.id] ?? 'none') !== 'none').map((d) => ({ id: d.id, operate: rights[d.id] === 'operate' }));
  const complete = !!name.trim() && chosen.length > 0 && (!!device || !!code.trim());

  const dirty = !!code || name !== (device?.name ?? '') || dashboards.some((d) => (rights[d.id] ?? 'none') !== (initialRights[d.id] ?? 'none'));
  useEffect(() => {
    onDirty(dirty);
    return () => onDirty(false);
  }, [dirty, onDirty]);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!complete || busy) return;
    setBusy(true);
    setError('');
    try {
      const request = { name: name.trim(), dashboards: chosen };
      if (device) await updateDevice(device.id, request);
      else await approveDevice({ ...request, code });
      onSaved();
    } catch (err) {
      setError(err instanceof ApiError && err.status === 404 && !device ? t('devices.wrongCode') : err instanceof ApiError && err.status === 403 ? t('devices.forbidden') : errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <form className="p-4 space-y-4" onSubmit={(event) => void submit(event)} data-testid="device-form">
      {!device && (
        <label className="block text-sm text-fg">
          {t('devices.code')}
          <input className={`${inputClass} mt-1 font-mono uppercase`} value={code} onChange={(event) => setCode(event.target.value)} autoFocus autoComplete="off" spellCheck={false} maxLength={12} />
          <span className="block mt-1 text-xs text-muted">{t('devices.codeHint')}</span>
        </label>
      )}
      <label className="block text-sm text-fg">
        {t('devices.name')}
        <input className={`${inputClass} mt-1`} value={name} onChange={(event) => setName(event.target.value)} placeholder={t('devices.namePlaceholder')} maxLength={64} />
      </label>
      <fieldset className="space-y-1.5">
        <legend className="text-sm text-fg mb-1">{t('devices.rights')}</legend>
        {dashboards.map((d) => (
          <label key={d.id} className="flex items-center justify-between gap-3 text-sm text-fg">
            <span className="min-w-0 truncate">{dashboardName(d)}</span>
            <select className={`${inputClass} !w-44 shrink-0`} value={rights[d.id] ?? 'none'} onChange={(event) => setRights({ ...rights, [d.id]: event.target.value as Right })}>
              <option value="none">{t('devices.right.none')}</option>
              <option value="view">{t('devices.right.view')}</option>
              <option value="operate">{t('devices.right.operate')}</option>
            </select>
          </label>
        ))}
      </fieldset>
      {error && (
        <p className="text-sm text-danger" role="alert">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <button type="button" className={quiet} onClick={onCancel}>
          {t('devices.cancel')}
        </button>
        <button type="submit" className={primary} disabled={!complete || busy}>
          {device ? t('devices.save') : t('devices.approve')}
        </button>
      </div>
    </form>
  );
}

/** The paired screens: approve a new one, change what it may do, end its access. */
export function DevicesDialog({ onClose }: { onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const [devices, setDevices] = useState<Device[] | null>(null);
  const [dashboards, setDashboards] = useState<DashboardSummary[]>([]);
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState<Device | 'new' | null>(null);
  const [asked, setAsked] = useState<string | null>(null);
  const [error, setError] = useState('');
  const [dirty, setDirty] = useState(false);
  const dashboardName = useDashboardName();

  const load = useCallback(async () => {
    try {
      const [list, all] = await Promise.all([fetchDevices(), fetchDashboards()]);
      setDevices(list);
      setDashboards(all);
      setError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) setOpen(true);
      else setError(errorMessage(err));
    }
  }, []);
  useEffect(() => void load(), [load]);

  const revoke = async (id: string) => {
    if (asked !== id) return setAsked(id);
    setAsked(null);
    try {
      await revokeDevice(id);
    } catch (err) {
      return setError(err instanceof ApiError && err.status === 403 ? t('devices.forbidden') : errorMessage(err));
    }
    await load();
  };

  const seen = (device: Device) =>
    device.lastSeen ? t('devices.seen', { time: new Date(device.lastSeen).toLocaleString(i18n.language, { dateStyle: 'medium', timeStyle: 'short' }) }) : t('devices.neverSeen');

  return (
    <Dialog title={t('devices.title')} onClose={onClose} testId="devices-dialog" dirty={dirty}>
      {open ? (
        <p className="p-4 text-sm text-muted">{t('devices.noLogins')}</p>
      ) : editing ? (
        <DeviceForm
          device={editing === 'new' ? null : editing}
          dashboards={dashboards}
          onDirty={setDirty}
          onCancel={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            void load();
          }}
        />
      ) : (
        <div className="p-4 space-y-4">
          {error && (
            <p className="text-sm text-danger" role="alert">
              {error}
            </p>
          )}
          {devices && devices.length > 0 && (
            <ul className="divide-y divide-line border border-line rounded">
              {devices.map((device) => (
                <li key={device.id} className="flex items-center gap-3 px-3 py-2">
                  <MonitorSmartphone className="w-4 h-4 text-muted shrink-0" aria-hidden="true" />
                  <div className="flex-1 min-w-0 text-sm text-fg">
                    <div className="font-medium truncate">{device.name}</div>
                    <div className="text-xs text-muted">
                      {device.dashboards.map((d) => `${dashboardName(d)}: ${t(`devices.right.${d.operate ? 'operate' : 'view'}`)}`).join(', ') || t('devices.noRights')}
                    </div>
                    <div className="text-xs text-muted">{seen(device)}</div>
                  </div>
                  <button className={quiet} onClick={() => setEditing(device)} aria-label={t('devices.editName', { name: device.name })}>
                    {t('devices.edit')}
                  </button>
                  <button className={`${quiet} ${asked === device.id ? 'border-danger text-danger' : ''}`} onClick={() => void revoke(device.id)} aria-label={asked === device.id ? undefined : t('devices.revokeName', { name: device.name })}>
                    {asked === device.id ? t('devices.revokeSure') : t('devices.revoke')}
                  </button>
                </li>
              ))}
            </ul>
          )}
          {devices && (
            <button className={primary} onClick={() => setEditing('new')}>
              {t('devices.add')}
            </button>
          )}
        </div>
      )}
    </Dialog>
  );
}
