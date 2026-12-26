import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { X } from 'lucide-react';
import { fetchParameters } from '../../utils/api';
import { parameterName } from '../../schema/properties';
import type { ParametersResponse } from '../../types/generated';
import { fieldClass, smallButtonClass } from './types';

export interface ParameterFieldProps {
  id: string;
  /** "${NAME}", or "${}" while no name is chosen. */
  value: string;
  onChange: (value: unknown) => void;
  /** Back to a value that is entered. */
  onClear: () => void;
  /** Only such a field may use secret parameters. */
  credential: boolean;
}

/** A value that is not chosen yet; the field reports it until a name is there. */
export const NO_PARAMETER = '${}';

/** Takes the value of a setting from a parameter of the server, or another variable, by its name. */
export function ParameterField({ id, value, onChange, onClear, credential }: ParameterFieldProps) {
  const { t } = useTranslation();
  const [known, setKnown] = useState<ParametersResponse | null>(null);
  useEffect(() => {
    let active = true;
    fetchParameters()
      .then((result) => active && setKnown(result))
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);
  const name = value.slice(2, -1);
  const parameter = known?.parameters.find((p) => p.name === name);
  const invalid = parameterName(value) === undefined;
  let hint = '';
  let problem = '';
  if (invalid) problem = t(name === '' ? 'parameters.field.choose' : 'parameters.nameInvalid');
  else if (parameter?.kind === 'secret') {
    if (!credential) problem = t('parameters.field.secret');
    else hint = t('parameters.field.secretSet');
  } else if (parameter) hint = t('parameters.field.value', { value: String(parameter.value) });
  else if (known) hint = t('parameters.field.unknown');
  return (
    <div data-testid={`parameter-${id}`}>
      <div className="flex gap-1">
        <span className="self-center text-xs text-muted shrink-0">{t('parameters.field.label')}</span>
        <input
          id={id}
          type="text"
          list={`${id}-parameters`}
          autoComplete="off"
          spellCheck={false}
          className={`${fieldClass(problem || undefined)} font-mono`}
          value={name}
          onChange={(event) => onChange(`\${${event.target.value.trim()}}`)}
        />
        <button type="button" className={smallButtonClass} onClick={onClear} aria-label={t('parameters.field.clear')} title={t('parameters.field.clear')}>
          <X className="w-3.5 h-3.5" aria-hidden="true" />
        </button>
      </div>
      <datalist id={`${id}-parameters`}>
        {known?.parameters
          .filter((p) => credential || p.kind !== 'secret')
          .map((p) => (
            <option key={p.name} value={p.name}>
              {p.description}
            </option>
          ))}
      </datalist>
      {(problem || hint) && <div className={`mt-1 text-2xs leading-snug ${problem ? 'text-danger-text' : 'text-muted'}`}>{problem || hint}</div>}
    </div>
  );
}
