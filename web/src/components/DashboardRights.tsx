import { useTranslation } from 'react-i18next';
import { HOME_DASHBOARD } from '../lib/points';
import type { DashboardRight, DashboardSummary } from '../types/generated';
import { inputClass } from './config/types';

export type Right = 'none' | 'view' | 'operate';

/** What somebody may do with each dashboard, by its ID. */
export type DashboardChoice = Record<string, Right>;

export const choiceOf = (list: DashboardRight[]): DashboardChoice => Object.fromEntries(list.map((d) => [d.id, d.operate ? 'operate' : 'view']));

/** The rights a choice stands for, of the dashboards there are. */
export const rightsOf = (choice: DashboardChoice, dashboards: DashboardSummary[]): DashboardRight[] =>
  dashboards.filter((d) => (choice[d.id] ?? 'none') !== 'none').map((d) => ({ id: d.id, operate: choice[d.id] === 'operate' }));

export function useDashboardName() {
  const { t } = useTranslation();
  return (d: { id: string; name?: string }) => d.name || (d.id === HOME_DASHBOARD ? t('pointsPanel.home') : d.id);
}

export interface DashboardRightsProps {
  dashboards: DashboardSummary[];
  choice: DashboardChoice;
  onChange: (choice: DashboardChoice) => void;
  /** They see every dashboard anyway; only operating is a question. */
  seesAll?: boolean;
}

/** One line per dashboard: no access, view, or view and operate. */
export function DashboardRights({ dashboards, choice, onChange, seesAll = false }: DashboardRightsProps) {
  const { t } = useTranslation();
  const dashboardName = useDashboardName();
  const lowest = seesAll ? 'view' : 'none';
  return (
    <fieldset className="space-y-1.5">
      <legend className="text-sm text-fg mb-1">{t('devices.rights')}</legend>
      {dashboards.map((d) => (
        <label key={d.id} className="flex items-center justify-between gap-3 text-sm text-fg">
          <span className="min-w-0 truncate">{dashboardName(d)}</span>
          <select className={`${inputClass} !w-44 shrink-0`} value={choice[d.id] ?? lowest} onChange={(event) => onChange({ ...choice, [d.id]: event.target.value as Right })}>
            {!seesAll && <option value="none">{t('devices.right.none')}</option>}
            <option value="view">{t('devices.right.view')}</option>
            <option value="operate">{t('devices.right.operate')}</option>
          </select>
        </label>
      ))}
    </fieldset>
  );
}
