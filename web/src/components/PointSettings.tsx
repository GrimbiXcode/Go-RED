import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatValue, unitOf } from '../lib/points';
import { usePointStore } from '../store/pointStore';
import type { PointDefinition, PointKind, PointLimits, PointState } from '../types/generated';
import { inputClass } from './config/types';

export interface PointSettingsProps {
  path: string;
  /** The flow being edited, to tell when another one writes the point too. */
  flowId: string;
  /** What was changed here, or null; the tray saves it on Done. */
  edited: PointDefinition | null;
  onEdit: (point: PointDefinition | null) => void;
  error: string;
}

const KINDS: PointKind[] = ['auto', 'number', 'boolean', 'text'];
const LIMITS: (keyof PointLimits)[] = ['alarmLow', 'warnLow', 'warnHigh', 'alarmHigh'];

/** The settings of the data point a point node writes: they belong to the point, not to the node. */
export function PointSettings({ path, flowId, edited, onEdit, error }: PointSettingsProps) {
  const { t, i18n } = useTranslation();
  /** undefined while loading, null for a new point. */
  const [state, setState] = useState<PointState | null | undefined>(undefined);

  useEffect(() => {
    setState(undefined);
    onEdit(null);
    if (!path) return;
    let active = true;
    const timer = setTimeout(() => {
      usePointStore
        .getState()
        .read(path)
        .then((point) => active && setState(point))
        .catch(() => active && setState(undefined));
    }, 250);
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [path, onEdit]);

  if (!path || state === undefined) return null;

  const point: PointDefinition = edited ?? state?.definition ?? { path, kind: 'auto', limits: {} };
  const kind = point.kind === 'auto' ? (state?.kind ?? 'auto') : point.kind;
  const edit = (patch: Partial<PointDefinition>) => onEdit({ ...point, ...patch, path });
  const numeric = (value: string) => (value.trim() === '' || !Number.isFinite(Number(value)) ? undefined : Number(value));
  const value = state && formatValue(state, i18n.language, { on: t('point.on'), off: t('point.off') });

  const field = (id: string, label: string, control: JSX.Element) => (
    <div>
      <label htmlFor={`point-${id}`} className="block text-xs font-medium text-muted mb-1">
        {label}
      </label>
      {control}
    </div>
  );
  const text = (key: 'name' | 'unit' | 'trueText' | 'falseText', placeholder = '') => (
    <input id={`point-${key}`} type="text" className={inputClass} value={point[key] ?? ''} placeholder={placeholder} onChange={(event) => edit({ [key]: event.target.value })} />
  );
  const number = (key: string, current: number | undefined, onChange: (value: number | undefined) => void, step = 'any', min?: number) => (
    <input id={`point-${key}`} type="number" step={step} min={min} className={inputClass} value={current ?? ''} onChange={(event) => onChange(numeric(event.target.value))} />
  );

  return (
    <fieldset className="mt-4 bg-surface rounded p-3 space-y-3" data-testid="point-settings">
      <legend className="sr-only">{t('point.title')}</legend>
      <div>
        <div className="text-xs font-semibold text-fg">{t('point.title')}</div>
        <div className="text-2xs text-muted">{t('point.hint')}</div>
      </div>
      <div className="text-xs text-fg" data-testid="point-current">
        {!state ? t('point.fresh') : value === null ? t('point.noValue') : t('point.current', { value: `${value} ${unitOf(state)}`.trim() })}
      </div>
      {state?.active && state.source && state.source.flowId !== flowId && <div className="text-xs text-warn-text">{t('point.otherSource', { flow: state.source.flowName })}</div>}
      {field('name', t('point.name'), text('name', path.slice(path.lastIndexOf('/') + 1)))}
      {field(
        'kind',
        t('point.kind'),
        <select id="point-kind" className={inputClass} value={point.kind} onChange={(event) => edit({ kind: event.target.value as PointKind })}>
          {KINDS.map((k) => (
            <option key={k} value={k}>
              {t(`point.kinds.${k}`)}
            </option>
          ))}
        </select>
      )}
      {(kind === 'number' || kind === 'auto') && (
        <>
          <div className="grid grid-cols-2 gap-2">
            {field('unit', t('point.unit'), text('unit'))}
            {field('decimals', t('point.decimals'), number('decimals', point.decimals, (decimals) => edit({ decimals }), '1', 0))}
          </div>
          <div className="grid grid-cols-2 gap-2">
            {LIMITS.map((key) => (
              <div key={key}>{field(key, t(`point.${key}`), number(key, point.limits[key], (limit) => edit({ limits: { ...point.limits, [key]: limit } })))}</div>
            ))}
          </div>
        </>
      )}
      {kind === 'boolean' && (
        <div className="grid grid-cols-2 gap-2">
          {field('trueText', t('point.trueText'), text('trueText', t('point.on')))}
          {field('falseText', t('point.falseText'), text('falseText', t('point.off')))}
        </div>
      )}
      <div>
        {field('expectedEvery', t('point.expectedEvery'), number('expectedEvery', point.expectedEvery || undefined, (every) => edit({ expectedEvery: every ?? 0 }), '1', 0))}
        <div className="mt-1 text-2xs text-muted">{t('point.expectedHint')}</div>
      </div>
      {error && (
        <div className="text-xs text-danger-text" role="alert">
          {error}
        </div>
      )}
    </fieldset>
  );
}
