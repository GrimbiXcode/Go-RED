import { useTranslation } from 'react-i18next';
import type { ControlGuard, ControlKind, PointControl, PointDefinition, PointKind, PointOption } from '../types/generated';
import { inputClass, smallButtonClass } from './config/types';

const CONTROLS: ControlKind[] = ['switch', 'button', 'slider', 'select'];
/** The kind of point a control needs; a button goes with any. */
const KIND_OF: Partial<Record<ControlKind, PointKind>> = { switch: 'boolean', slider: 'number', select: 'text' };
/** A long press only makes sense where one tap operates. */
const canHold = (kind: ControlKind) => kind === 'switch' || kind === 'button';

/** The kind a point must have because of its control, if any. */
export const requiredKind = (point: PointDefinition): PointKind | undefined => point.control && KIND_OF[point.control.kind];

/** The point with another control, and the kind that goes with it. */
export function withControl(point: PointDefinition, kind: ControlKind | ''): PointDefinition {
  if (!kind) {
    const { control: _dropped, ...rest } = point;
    return rest;
  }
  const { noFeedback, timeout, guard } = point.control ?? {};
  const control: PointControl = { kind, noFeedback, timeout, guard: guard === 'hold' && !canHold(kind) ? 'confirm' : guard };
  if (kind === 'slider') Object.assign(control, { min: 0, max: 100, step: 1 });
  if (kind === 'select') control.options = [{ value: '' }];
  return { ...point, kind: KIND_OF[kind] ?? point.kind, control };
}

/** The control a command node most likely wants for a point that has none. */
export const suggestedControl = (kind: PointKind): ControlKind => (kind === 'number' ? 'slider' : kind === 'text' ? 'button' : 'switch');

export interface PointControlSettingsProps {
  point: PointDefinition;
  onEdit: (point: PointDefinition) => void;
}

/** How a data point is operated from the dashboard. */
export function PointControlSettings({ point, onEdit }: PointControlSettingsProps) {
  const { t } = useTranslation();
  const { control } = point;
  const edit = (patch: Partial<PointControl>) => control && onEdit({ ...point, control: { ...control, ...patch } });
  const options = control?.options ?? [];
  const editOption = (index: number, patch: Partial<PointOption>) => edit({ options: options.map((option, i) => (i === index ? { ...option, ...patch } : option)) });

  const label = (id: string, text: string) => (
    <label htmlFor={`point-${id}`} className="block text-xs font-medium text-muted mb-1">
      {text}
    </label>
  );
  const number = (key: 'min' | 'max' | 'step' | 'timeout', placeholder = '') => (
    <div>
      {label(`control-${key}`, t(`point.control.${key}`))}
      <input
        id={`point-control-${key}`}
        type="number"
        step={key === 'timeout' ? '1' : 'any'}
        min={key === 'timeout' ? 0 : undefined}
        className={inputClass}
        value={control?.[key] ?? (key === 'min' ? 0 : '')}
        placeholder={placeholder}
        onChange={(event) => edit({ [key]: event.target.value === '' ? undefined : Number(event.target.value) })}
      />
    </div>
  );

  return (
    <fieldset className="border-t border-line pt-3 space-y-3" data-testid="point-control-settings">
      <legend className="sr-only">{t('point.control.title')}</legend>
      <div>
        {label('control', t('point.control.title'))}
        <select id="point-control" className={inputClass} value={control?.kind ?? ''} onChange={(event) => onEdit(withControl(point, event.target.value as ControlKind | ''))}>
          <option value="">{t('point.control.none')}</option>
          {CONTROLS.map((kind) => (
            <option key={kind} value={kind}>
              {t(`point.control.kinds.${kind}`)}
            </option>
          ))}
        </select>
        {control && <div className="mt-1 text-2xs text-muted">{t('point.control.hint')}</div>}
      </div>
      {control?.kind === 'button' && (
        <div>
          {label('control-label', t('point.control.label'))}
          <input id="point-control-label" type="text" className={inputClass} value={control.label ?? ''} onChange={(event) => edit({ label: event.target.value })} />
        </div>
      )}
      {control?.kind === 'slider' && (
        <div className="grid grid-cols-3 gap-2">
          {number('min')}
          {number('max')}
          {number('step')}
        </div>
      )}
      {control?.kind === 'select' && (
        <div>
          <div className="text-xs font-medium text-muted mb-1">{t('point.control.options')}</div>
          <div className="space-y-1">
            {options.map((option, index) => (
              <div key={index} className="flex items-center gap-1" data-testid="point-option">
                <input
                  id={`point-option-value-${index}`}
                  type="text"
                  className={inputClass}
                  value={option.value}
                  placeholder={t('point.control.optionValue')}
                  aria-label={`${t('point.control.optionValue')} ${index + 1}`}
                  onChange={(event) => editOption(index, { value: event.target.value })}
                />
                <input
                  id={`point-option-label-${index}`}
                  type="text"
                  className={inputClass}
                  value={option.label ?? ''}
                  placeholder={t('point.control.optionLabel')}
                  aria-label={`${t('point.control.optionLabel')} ${index + 1}`}
                  onChange={(event) => editOption(index, { label: event.target.value })}
                />
                <button
                  type="button"
                  className={smallButtonClass}
                  disabled={options.length === 1}
                  aria-label={t('point.control.removeOption', { number: index + 1 })}
                  onClick={() => edit({ options: options.filter((_, i) => i !== index) })}
                >
                  ✕
                </button>
              </div>
            ))}
          </div>
          <button type="button" className={smallButtonClass} onClick={() => edit({ options: [...options, { value: '' }] })} data-testid="point-option-add">
            + {t('point.control.addOption')}
          </button>
        </div>
      )}
      {control && (
        <>
          <div>
            <label className="flex items-center gap-2 text-xs text-fg">
              <input id="point-control-noFeedback" type="checkbox" className="h-4 w-4 accent-accent" checked={!!control.noFeedback} onChange={(event) => edit({ noFeedback: event.target.checked })} />
              {t('point.control.noFeedback')}
            </label>
            <div className="mt-1 text-2xs text-muted">{t(control.noFeedback ? 'point.control.noFeedbackHint' : control.kind === 'button' ? 'point.control.buttonFeedbackHint' : 'point.control.feedbackHint')}</div>
          </div>
          {!control.noFeedback && number('timeout', '5')}
          <div>
            {label('control-guard', t('point.control.guard'))}
            <select id="point-control-guard" className={inputClass} value={control.guard ?? ''} onChange={(event) => edit({ guard: event.target.value as ControlGuard })}>
              <option value="">{t('point.control.guards.none')}</option>
              <option value="confirm">{t('point.control.guards.confirm')}</option>
              {canHold(control.kind) && <option value="hold">{t('point.control.guards.hold')}</option>}
            </select>
          </div>
        </>
      )}
    </fieldset>
  );
}
