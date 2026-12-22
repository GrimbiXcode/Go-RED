import { useTranslation } from 'react-i18next';
import type { ControlGuard, ControlKind, FormField, FormFieldKind, PointControl, PointDefinition, PointKind, PointOption } from '../types/generated';
import { inputClass, smallButtonClass } from './config/types';

const CONTROLS: ControlKind[] = ['switch', 'button', 'slider', 'select', 'form'];
const FIELD_KINDS: FormFieldKind[] = ['text', 'number', 'boolean', 'select', 'date'];
/** The kind of point a control needs; a button or a form goes with any. */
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
  const control: PointControl = { kind, noFeedback, timeout, guard: kind === 'form' ? undefined : guard === 'hold' && !canHold(kind) ? 'confirm' : guard };
  if (kind === 'form') control.fields = [{ name: '', kind: 'text' }];
  if (kind === 'slider') Object.assign(control, { min: 0, max: 100, step: 1 });
  if (kind === 'select') control.options = [{ value: '' }];
  return { ...point, kind: KIND_OF[kind] ?? point.kind, control };
}

/** The control a command node most likely wants for a point that has none. */
export const suggestedControl = (kind: PointKind): ControlKind => (kind === 'number' ? 'slider' : ['text', 'table', 'image'].includes(kind) ? 'button' : 'switch');

/** The fields of a form. */
function FormFieldList({ fields, onEdit }: { fields: FormField[]; onEdit: (fields: FormField[]) => void }) {
  const { t } = useTranslation();
  const change = (index: number, patch: Partial<FormField>) => onEdit(fields.map((field, i) => (i === index ? { ...field, ...patch } : field)));
  const text = (key: 'name' | 'label') => t(`point.control.field.${key}`);
  return (
    <div>
      <div className="text-xs font-medium text-muted mb-1">{t('point.control.field.title')}</div>
      <div className="space-y-2">
        {fields.map((field, index) => (
          <div key={index} className="border border-line rounded p-2 space-y-1" data-testid="point-field">
            <div className="flex items-center gap-1">
              <input type="text" className={inputClass} value={field.name} placeholder={text('name')} aria-label={`${text('name')} ${index + 1}`} onChange={(event) => change(index, { name: event.target.value })} />
              <input type="text" className={inputClass} value={field.label ?? ''} placeholder={text('label')} aria-label={`${text('label')} ${index + 1}`} onChange={(event) => change(index, { label: event.target.value })} />
              <button type="button" className={smallButtonClass} disabled={fields.length === 1} aria-label={t('point.control.field.remove', { number: index + 1 })} onClick={() => onEdit(fields.filter((_, i) => i !== index))}>
                ✕
              </button>
            </div>
            <div className="flex items-center gap-2">
              <select
                className={inputClass}
                value={field.kind}
                aria-label={`${t('point.kind')} ${index + 1}`}
                onChange={(event) => {
                  const kind = event.target.value as FormFieldKind;
                  change(index, { kind, options: kind === 'select' ? [''] : undefined });
                }}
              >
                {FIELD_KINDS.map((kind) => (
                  <option key={kind} value={kind}>
                    {t(`point.control.field.kinds.${kind}`)}
                  </option>
                ))}
              </select>
              {field.kind !== 'boolean' && (
                <label className="flex items-center gap-1 text-xs text-fg">
                  <input type="checkbox" className="h-4 w-4 accent-accent" checked={!!field.required} onChange={(event) => change(index, { required: event.target.checked })} />
                  {t('point.control.field.required')}
                </label>
              )}
            </div>
            {field.kind === 'select' && (
              <textarea className={inputClass} rows={3} value={(field.options ?? []).join('\n')} placeholder={t('point.control.field.options')} aria-label={`${t('point.control.field.options')} ${index + 1}`} onChange={(event) => change(index, { options: event.target.value.split('\n') })} />
            )}
          </div>
        ))}
      </div>
      <button type="button" className={smallButtonClass} onClick={() => onEdit([...fields, { name: '', kind: 'text' }])} data-testid="point-field-add">
        + {t('point.control.field.add')}
      </button>
    </div>
  );
}

export interface PointControlSettingsProps {
  point: PointDefinition;
  /** Something takes what is operated: a running flow, or the command node being edited. */
  listening: boolean;
  onEdit: (point: PointDefinition) => void;
}

/** How a data point is operated from the dashboard. */
export function PointControlSettings({ point, listening, onEdit }: PointControlSettingsProps) {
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
  const number = (key: 'min' | 'max' | 'step') => (
    <div>
      {label(`control-${key}`, t(`point.control.${key}`))}
      <input
        id={`point-control-${key}`}
        type="number"
        step="any"
        className={inputClass}
        value={control?.[key] ?? (key === 'min' ? 0 : '')}
        onChange={(event) => edit({ [key]: event.target.value === '' ? undefined : Number(event.target.value) })}
      />
    </div>
  );

  return (
    <div className="space-y-3" data-testid="point-control-settings">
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
        {control && !listening && <div className="mt-1 text-2xs text-warn-text">{t('point.control.notListening')}</div>}
      </div>
      {(control?.kind === 'button' || control?.kind === 'form') && (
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
      {control?.kind === 'form' && <FormFieldList fields={control.fields ?? []} onEdit={(fields) => edit({ fields })} />}
      {control && (
        <>
          <div>
            <div className="flex items-center justify-between gap-2 text-xs text-fg min-h-[30px]">
              <label className="flex items-center gap-2">
                <input id="point-control-feedback" type="checkbox" className="h-4 w-4 accent-accent" checked={!control.noFeedback} onChange={(event) => edit({ noFeedback: !event.target.checked })} />
                {t('point.control.feedback')}
              </label>
              {!control.noFeedback && (
                <span className="flex items-center gap-1">
                  <input
                    id="point-control-timeout"
                    type="number"
                    step="1"
                    min={0}
                    className={`${inputClass} !w-16`}
                    value={control.timeout ?? ''}
                    placeholder="5"
                    aria-label={t('point.control.timeout')}
                    onChange={(event) => edit({ timeout: event.target.value === '' ? undefined : Number(event.target.value) })}
                  />
                  s
                </span>
              )}
            </div>
            {!control.noFeedback && <div className="mt-1 text-2xs text-muted">{t('point.control.feedbackHint')}</div>}
          </div>
          {/* Filling in a form is no accident. */}
          {control.kind !== 'form' && (
          <div>
            {label('control-guard', t('point.control.guard'))}
            <select id="point-control-guard" className={inputClass} value={control.guard ?? ''} onChange={(event) => edit({ guard: event.target.value as ControlGuard })}>
              <option value="">{t('point.control.guards.none')}</option>
              <option value="confirm">{t('point.control.guards.confirm')}</option>
              {canHold(control.kind) && <option value="hold">{t('point.control.guards.hold')}</option>}
            </select>
          </div>
          )}
        </>
      )}
    </div>
  );
}
