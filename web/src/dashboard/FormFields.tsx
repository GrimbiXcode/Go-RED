import { useId, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { FormField } from '../types/generated';

export type FormValues = Record<string, string | number | boolean>;

const TYPES = { text: 'text', number: 'number', date: 'date' } as const;

/** Reads the fields; one that is empty is left out. */
function read(form: HTMLFormElement, fields: FormField[]): FormValues {
  const values: FormValues = {};
  fields.forEach((field, index) => {
    const input = form.elements.namedItem(`field-${index}`) as HTMLInputElement | HTMLSelectElement;
    if (field.kind === 'boolean') values[field.name] = (input as HTMLInputElement).checked;
    else if (input.value.trim() !== '') values[field.name] = field.kind === 'number' ? Number(input.value) : input.value;
  });
  return values;
}

/** The fields of a form control or a question; `children` stand beside the button that sends. */
export function FormFields({ fields, submit, disabled, onSubmit, children }: { fields: FormField[]; submit: string; disabled: boolean; onSubmit: (values: FormValues) => void; children?: ReactNode }) {
  const { t } = useTranslation();
  const id = useId();
  const send = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!disabled) onSubmit(read(event.currentTarget, fields));
  };
  return (
    <form className="db-form" onSubmit={send}>
      {fields.map((field, index) => {
        const common = { id: `${id}-${index}`, name: `field-${index}` };
        const label = field.label || field.name;
        if (field.kind === 'boolean') {
          return (
            <label key={field.name} className="db-check">
              <input {...common} type="checkbox" /> {label}
            </label>
          );
        }
        return (
          <div key={field.name}>
            <label htmlFor={common.id}>
              {label}
              {!field.required && <small> {t('dashboard.optional')}</small>}
            </label>
            {field.kind === 'select' ? (
              <select {...common} className="db-select" required={field.required} defaultValue="">
                <option value="">{t('dashboard.choose')}</option>
                {(field.options ?? []).map((option) => (
                  <option key={option} value={option}>
                    {option}
                  </option>
                ))}
              </select>
            ) : (
              <input {...common} className="db-field" type={TYPES[field.kind]} step={field.kind === 'number' ? 'any' : undefined} maxLength={field.kind === 'text' ? 2000 : undefined} required={field.required} autoComplete="off" />
            )}
          </div>
        );
      })}
      <div className="db-row">
        <button type="submit" className="db-button db-solid" disabled={disabled}>
          {submit}
        </button>
        {children}
      </div>
    </form>
  );
}
