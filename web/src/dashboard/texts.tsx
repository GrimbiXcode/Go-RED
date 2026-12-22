import { useTranslation } from 'react-i18next';
import { formatNumber, formatValue, unitOf } from '../lib/points';
import type { PointState } from '../types/generated';
import { ageOf, conditionOf, formatAge, triggers } from './condition';

/** The texts of a point: its value, and what there is to say about it. */
export function usePointTexts() {
  const { t, i18n } = useTranslation();
  const language = i18n.language;
  /** The text of a value without its unit; null when there is none. */
  const value = (point: PointState, of: PointState['value'] = point.value): string | null => {
    const option = point.definition.control?.options?.find((o) => o.value === of);
    return option ? option.label || option.value : formatValue({ ...point, value: of }, language, { on: t('dashboard.on'), off: t('dashboard.off'), image: t('dashboard.image'), rows: (count) => t('dashboard.rows', { count }) });
  };
  /** The same with its unit. */
  const full = (point: PointState, of: PointState['value'] = point.value): string => [value(point, of), unitOf({ ...point, value: of })].filter(Boolean).join('\u00a0');
  const limit = (point: PointState, number: number) => [formatNumber(number, language, point.definition.decimals), point.definition.unit].filter(Boolean).join('\u00a0');
  const status = (point: PointState, now: number): string => {
    const age = formatAge(ageOf(point, now), language);
    const last = point.level === 'alarm' ? `, ${t('dashboard.lastAlarm')}` : point.level === 'warning' ? `, ${t('dashboard.lastWarning')}` : '';
    switch (conditionOf(point, now)) {
      case 'empty':
        return point.active ? t('dashboard.waiting') : t('dashboard.stopped');
      case 'stopped':
        return t('dashboard.stoppedAgo', { age }) + last;
      case 'stale':
        return t('dashboard.staleAgo', { age }) + last;
      default:
        if (point.level === 'normal' || point.limit === undefined) return '';
        return t(`dashboard.${point.level}${point.limitHigh ? 'Above' : 'Below'}`, { limit: limit(point, point.limit) });
    }
  };
  /** What a command does: the value it asks for, or the text of the button. */
  const target = (point: PointState, of: PointState['value']): string => {
    const { control } = point.definition;
    return control && triggers(control) ? control.label || t(control.kind === 'form' ? 'dashboard.fillIn' : 'dashboard.trigger') : full(point, of);
  };
  return { value, full, limit, status, target, language };
}

/** The value of a point, large; `of` shows another value in its place. */
export function Value({ point, of = point.value, small = false, none }: { point: PointState; of?: PointState['value']; small?: boolean; none?: string }) {
  const { t } = useTranslation();
  const { value } = usePointTexts();
  const text = value(point, of);
  if (text === null) return <span className="db-value db-words">{none ?? t('dashboard.noValue')}</span>;
  const unit = unitOf({ ...point, value: of });
  return (
    <span className={`db-value ${typeof of === 'number' && !small ? '' : 'db-words'}`} data-testid="tile-value">
      {text}
      {unit && <small>{unit}</small>}
    </span>
  );
}
