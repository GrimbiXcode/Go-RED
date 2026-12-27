import { useTranslation } from 'react-i18next';
import { useStandbyStore } from '../store/standbyStore';

/** Says in the status bar which server of a standby group this is, above all if no flows run here. */
export function StandbyHint() {
  const { t } = useTranslation();
  const standby = useStandbyStore((state) => state.standby);
  if (!standby?.held) return null;
  if (standby.active) {
    return (
      <span className="whitespace-nowrap" title={t('fleet.standby.activeHint', { group: standby.group })} data-testid="standby" data-active="true">
        {t('fleet.standby.isActive')}
      </span>
    );
  }
  const alarm = standby.reason !== 'reserve';
  return (
    <span className={`whitespace-nowrap font-medium ${alarm ? 'text-danger-text' : 'text-warn-text'}`} title={standbyReason(t, standby)} data-testid="standby" data-active="false">
      {t(alarm ? 'fleet.standby.isStopped' : 'fleet.standby.isReserve')}
    </span>
  );
}

/** Why no flows run here. */
export function standbyReason(t: (key: string, values?: Record<string, unknown>) => string, standby: { reason?: string; group?: string; holder?: string }): string {
  if (standby.reason === 'orphan') return t('fleet.standby.why.orphan');
  if (standby.reason === 'hub') return t('fleet.standby.why.hub', { group: standby.group });
  return standby.holder ? t('fleet.standby.why.reserve', { group: standby.group, server: standby.holder }) : t('fleet.standby.why.nobody', { group: standby.group });
}
