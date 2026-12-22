import { useTranslation } from 'react-i18next';
import { isRefType } from '../../schema/properties';
import { fieldClass, type WidgetProps } from './types';

interface TypedValue {
  type: string;
  value?: string;
  path?: string;
}

/** An empty type stands for no value ("nothing"); a property has to offer it. */
const ALL_TYPES = ['', 'msg', 'flow', 'global', 'str', 'num', 'bool', 'json', 'bin', 're', 'date', 'jsonata', 'env'];

/** Formats of the date type: milliseconds since the epoch, ISO 8601, a date object. */
const DATE_FORMATS = ['', 'iso', 'object'];

/** The text stored for a type: what its control cannot show is not kept from the type before. */
function textFor(type: string, text: string): string {
  if (type === 'bool') return text === 'true' ? 'true' : 'false';
  if (type === 'date') return DATE_FORMATS.includes(text) ? text : '';
  return type === '' ? '' : text;
}

/** Types edited in a monospace text area. */
const AREA_TYPES = ['json', 'bin', 'jsonata'];

function normalize(raw: unknown, fallbackType: string): TypedValue {
  const typed = (raw && typeof raw === 'object' ? raw : {}) as Partial<TypedValue>;
  const type = typed.type || fallbackType;
  const text = typed.path !== undefined ? String(typed.path) : typed.value !== undefined ? String(typed.value) : '';
  return isRefType(type) ? { type, path: text } : { type, value: text };
}

/**
 * Node-RED's typed input: a type picker (msg., flow., global., string,
 * number, boolean, JSON, buffer, regular expression, timestamp, JSONata
 * expression, env) next to the value. Reference types are stored as
 * {type, path}, all others as {type, value}.
 */
export function TypedInputWidget({ id, property, value, onChange, error }: WidgetProps) {
  const { t } = useTranslation();
  const types = (property.typedInput?.types || ALL_TYPES.slice(1)).filter((type) => ALL_TYPES.includes(type));
  const current = normalize(value, types.includes('') ? '' : property.typedInput?.default || types[0] || 'str');
  const text = current.path ?? current.value ?? '';

  const emit = (type: string, nextText: string) => {
    const stored = textFor(type, nextText);
    onChange(isRefType(type) ? { type, path: stored } : { type, value: stored });
  };

  return (
    <div className="flex gap-1" data-testid={`typed-input-${id}`}>
      <select
        className={`${fieldClass(error)} !w-auto shrink-0 font-mono`}
        value={current.type}
        onChange={(event) => emit(event.target.value, text)}
        aria-label={t('widgets.typedType')}
      >
        {types.map((type) => (
          <option key={type} value={type}>
            {t(`widgets.typed.${type || 'nothing'}`)}
          </option>
        ))}
      </select>
      {current.type === '' ? null : current.type === 'bool' ? (
        <select id={id} className={fieldClass(error)} value={text === 'true' ? 'true' : 'false'} onChange={(event) => emit(current.type, event.target.value)}>
          <option value="true">{t('widgets.true')}</option>
          <option value="false">{t('widgets.false')}</option>
        </select>
      ) : current.type === 'date' ? (
        <select id={id} className={fieldClass(error)} value={DATE_FORMATS.includes(text) ? text : ''} onChange={(event) => emit(current.type, event.target.value)}>
          {DATE_FORMATS.map((format) => (
            <option key={format} value={format}>
              {t(`widgets.dateFormat.${format || 'ms'}`)}
            </option>
          ))}
        </select>
      ) : AREA_TYPES.includes(current.type) ? (
        <textarea
          id={id}
          className={`${fieldClass(error)} font-mono`}
          rows={2}
          value={text}
          placeholder={current.type === 'jsonata' ? 'payload.value * 2' : current.type === 'bin' ? '[1, 2, 3]' : ''}
          onChange={(event) => emit(current.type, event.target.value)}
          spellCheck={false}
        />
      ) : (
        <input
          id={id}
          type="text"
          className={`${fieldClass(error)} ${isRefType(current.type) || current.type === 're' ? 'font-mono' : ''}`}
          value={text}
          placeholder={isRefType(current.type) ? 'payload' : property.placeholder || ''}
          onChange={(event) => emit(current.type, event.target.value)}
        />
      )}
    </div>
  );
}
