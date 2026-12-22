import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatValue, unitOf } from '../lib/points';
import { usePointStore } from '../store/pointStore';
import type { PointColumn, PointDefinition, PointKind, PointLimits, PointRange, PointState } from '../types/generated';
import { inputClass, smallButtonClass } from './config/types';
import { PointControlSettings, requiredKind, suggestedControl, withControl } from './PointControlSettings';

export interface PointSettingsProps {
  path: string;
  /** The flow being edited, to tell when another one writes the point too; empty without a node around it. */
  flowId: string;
  /** What was changed here, or null; the tray saves it on Done. */
  edited: PointDefinition | null;
  /** suggested: nobody changed anything yet, it is a proposal for a command node. */
  onEdit: (point: PointDefinition | null, suggested?: boolean) => void;
  error: string;
  /** The node takes commands for the point (command) instead of writing it: a point without a control gets a suggestion. */
  operates?: boolean;
}

const KINDS: PointKind[] = ['auto', 'number', 'boolean', 'text', 'table', 'image'];
/** For how many days a history can be kept. */
const HISTORY_DAYS = [1, 7, 30, 90, 366];
const LIMITS: (keyof PointLimits)[] = ['alarmLow', 'warnLow', 'warnHigh', 'alarmHigh'];

/** Which properties of the rows a table shows, and in which order. */
function PointColumns({ columns, onEdit }: { columns: PointColumn[]; onEdit: (columns: PointColumn[]) => void }) {
  const { t } = useTranslation();
  const change = (index: number, patch: Partial<PointColumn>) => onEdit(columns.map((column, i) => (i === index ? { ...column, ...patch } : column)));
  return (
    <div data-testid="point-columns">
      <div className="text-xs font-medium text-muted mb-1">{t('point.columns.title')}</div>
      <div className="space-y-1">
        {columns.map((column, index) => (
          <div key={index} className="flex items-center gap-1">
            <input type="text" className={inputClass} value={column.key} placeholder={t('point.columns.key')} aria-label={`${t('point.columns.key')} ${index + 1}`} onChange={(event) => change(index, { key: event.target.value })} />
            <input type="text" className={inputClass} value={column.label ?? ''} placeholder={t('point.columns.label')} aria-label={`${t('point.columns.label')} ${index + 1}`} onChange={(event) => change(index, { label: event.target.value })} />
            <button type="button" className={smallButtonClass} aria-label={t('point.columns.remove', { number: index + 1 })} onClick={() => onEdit(columns.filter((_, i) => i !== index))}>
              ✕
            </button>
          </div>
        ))}
      </div>
      <button type="button" className={smallButtonClass} onClick={() => onEdit([...columns, { key: '' }])}>
        + {t('point.columns.add')}
      </button>
      {columns.length === 0 && <div className="mt-1 text-2xs text-muted">{t('point.columns.hint')}</div>}
    </div>
  );
}

/** The settings of the data point a point node writes or a command node listens to: they belong to the point, not to the node. */
export function PointSettings({ path, flowId, edited, onEdit, error, operates = false }: PointSettingsProps) {
  const { t, i18n } = useTranslation();
  /** undefined while loading, null for a new point. */
  const [state, setState] = useState<PointState | null | undefined>(undefined);

  const editedRef = useRef(edited);
  editedRef.current = edited;

  useEffect(() => {
    setState(undefined);
    // Coming back from another tab of the tray keeps what was edited.
    if (editedRef.current && editedRef.current.path !== path) {
      editedRef.current = null;
      onEdit(null);
    }
    if (!path) return;
    let active = true;
    const timer = setTimeout(() => {
      usePointStore
        .getState()
        .read(path)
        .then((loaded) => {
          if (!active) return;
          setState(loaded);
          if (!operates || editedRef.current || loaded?.definition.control) return;
          const definition: PointDefinition = loaded?.definition ?? { path, kind: 'auto', limits: {} };
          const kind = definition.kind === 'auto' ? (loaded?.kind ?? 'auto') : definition.kind;
          onEdit(withControl(definition, suggestedControl(kind)), true);
        })
        .catch(() => active && setState(undefined));
    }, 250);
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [path, onEdit, operates]);

  if (!path || state === undefined) return null;

  const point: PointDefinition = edited ?? state?.definition ?? { path, kind: 'auto', limits: {} };
  const kind = point.kind === 'auto' ? (state?.kind ?? 'auto') : point.kind;
  /** Settings that are there stay in sight, also where they make no sense. */
  const hasNumberSettings = !!point.unit || point.decimals !== undefined || !!point.range || Object.values(point.limits).some((limit) => limit !== undefined && limit !== null);
  const edit = (patch: Partial<PointDefinition>) => onEdit({ ...point, ...patch, path });
  /** While one end is empty the range is incomplete; the server says so when it is saved like that. */
  const editRange = (patch: { min?: number; max?: number }) => {
    const range = { ...point.range, ...patch };
    edit({ range: range.min === undefined && range.max === undefined ? undefined : (range as PointRange) });
  };
  const numeric = (value: string) => (value.trim() === '' || !Number.isFinite(Number(value)) ? undefined : Number(value));
  const value = state && formatValue(state, i18n.language, { on: t('point.on'), off: t('point.off'), image: t('point.kinds.image'), rows: (count) => t('point.rows', { count }) });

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
  const number = (key: string, current: number | undefined, onChange: (value: number | undefined) => void, step = 'any', min?: number, placeholder?: string) => (
    <input id={`point-${key}`} type="number" step={step} min={min} placeholder={placeholder} className={inputClass} value={current ?? ''} onChange={(event) => onChange(numeric(event.target.value))} />
  );

  return (
    <fieldset className="mt-4 bg-surface rounded p-3 space-y-3" aria-label={t('point.title')} data-testid="point-settings">
      <div>
        <div className="text-xs font-semibold text-fg">{t('point.title')}</div>
        {flowId && <div className="text-2xs text-muted">{t('point.hint')}</div>}
      </div>
      <div className="text-xs text-fg" data-testid="point-current">
        {!state ? t('point.fresh') : value === null ? t('point.noValue') : t('point.current', { value: `${value} ${unitOf(state)}`.trim() })}
      </div>
      {!operates && flowId && state?.active && state.source && state.source.flowId !== flowId && <div className="text-xs text-warn-text">{t('point.otherSource', { flow: state.source.flowName })}</div>}
      {field('name', t('point.name'), text('name', path.slice(path.lastIndexOf('/') + 1)))}
      <PointControlSettings point={point} listening={operates || !!state?.listening} onEdit={(next) => onEdit({ ...next, path })} />
      {/* The control may leave no choice. */}
      {!requiredKind(point) &&
        field(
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
      {kind === 'table' && <PointColumns columns={point.columns ?? []} onEdit={(columns) => edit({ columns })} />}
      {(kind === 'number' || (kind === 'auto' && (hasNumberSettings || !['button', 'form'].includes(point.control?.kind ?? '')))) && (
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
          <div>
            <div className="grid grid-cols-2 gap-2">
              {field('range-min', t('point.rangeMin'), number('range-min', point.range?.min, (min) => editRange({ min })))}
              {field('range-max', t('point.rangeMax'), number('range-max', point.range?.max, (max) => editRange({ max })))}
            </div>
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
        {field('expectedEvery', t('point.expectedEvery'), number('expectedEvery', point.expectedEvery || undefined, (every) => edit({ expectedEvery: every ?? 0 }), '1', 0, t('point.expectedNever')))}
        <div className="mt-1 text-2xs text-muted">{t('point.expectedHint')}</div>
      </div>
      {!['text', 'table', 'image'].includes(kind) && (
        <div>
          {field(
            'history',
            t('point.history'),
            <select id="point-history" className={inputClass} value={point.history ?? 0} onChange={(event) => edit({ history: Number(event.target.value) })}>
              <option value={0}>{t('point.historyOff')}</option>
              {[...new Set([...HISTORY_DAYS, ...(point.history ? [point.history] : [])])]
                .sort((a, b) => a - b)
                .map((count) => (
                  <option key={count} value={count}>
                    {t('point.historyDays', { count })}
                  </option>
                ))}
            </select>
          )}
        </div>
      )}
      {error && (
        <div className="text-xs text-danger-text" role="alert">
          {error}
        </div>
      )}
    </fieldset>
  );
}
