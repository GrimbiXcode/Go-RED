import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { Schema } from '../../types/generated';
import { groupProperties, isVisible, parameterName, resolveProperties, takesParameter, type ResolvedProperty } from '../../schema/properties';
import { isEmptyValue } from '../../schema/validate';
import { widgetRegistry } from './widgets';
import { NO_PARAMETER, ParameterField } from './ParameterField';
import { ExploreField } from './ExploreField';
import type { WidgetContext } from './types';

export type FieldErrors = Record<string, string>;

export interface PropertyFieldsProps {
  schema: Schema;
  config: Record<string, unknown>;
  onChange: (key: string, value: unknown) => void;
  errors?: FieldErrors;
  /** Error key prefix for nested schemas ("rules.0"). */
  prefix?: string;
  context: WidgetContext;
  setInvalid: (key: string, message: string | null) => void;
  compact?: boolean;
}

function Field({ prop, id, value, config, onChange, error: problem, required, context, setInvalid, compact, fixed }: {
  prop: ResolvedProperty;
  id: string;
  value: unknown;
  /** The whole form. */
  config: Record<string, unknown>;
  onChange: (value: unknown) => void;
  error?: string;
  required: boolean;
  context: WidgetContext;
  setInvalid: (message: string | null) => void;
  compact?: boolean;
  /** Its value cannot come from a parameter. */
  fixed?: boolean;
}) {
  const { t } = useTranslation();
  const Widget = widgetRegistry[prop.widget];
  // A field nobody has filled in yet is marked by its asterisk; it becomes an error once it is left empty.
  const [touched, setTouched] = useState(false);
  const error = touched || !isEmptyValue(value, prop.widget) ? problem : undefined;
  const touch = () => setTouched(true);
  const change = (next: unknown) => {
    touch();
    onChange(next);
  };
  const parameterized = !fixed && takesParameter(prop.widget);
  // A name that is still being typed keeps the field open; it must not be saved.
  const [typing, setTyping] = useState<string | null>(null);
  const parameter = parameterized ? (typing ?? (parameterName(value) !== undefined ? String(value) : null)) : null;
  const takeParameter = (next: string) => {
    const complete = parameterName(next) !== undefined;
    setTyping(complete ? null : next);
    setInvalid(complete ? null : t('parameters.field.choose'));
    if (complete) onChange(next);
  };
  const label = (
    <span className="flex items-baseline gap-2">
      <label htmlFor={id} className="text-xs font-medium text-muted">
        {prop.label}
        {required && <span className="text-danger ml-0.5">*</span>}
      </label>
      {parameterized && parameter === null && (
        <button
          type="button"
          className="text-2xs font-mono text-faint hover:text-accent-text opacity-0 group-hover/field:opacity-100 focus:opacity-100 [@media(hover:none)]:opacity-100"
          onClick={() => takeParameter(NO_PARAMETER)}
          aria-label={t('parameters.field.useFor', { field: prop.label })}
          title={t('parameters.field.use')}
        >
          {'${ }'}
        </button>
      )}
    </span>
  );
  const help = !compact && prop.schema.description ? <div className="mt-1 text-2xs text-faint leading-snug">{prop.schema.description}</div> : null;
  const errorLine = error ? (
    <div className="mt-1 text-2xs text-danger-text" data-testid="field-error" data-field={id}>
      {error}
    </div>
  ) : null;

  if (parameter !== null) {
    return (
      <div data-testid={`field-${id}`} data-widget="parameter">
        <div className="mb-1">{label}</div>
        <ParameterField
          id={id}
          value={parameter}
          credential={prop.widget === 'credential'}
          onChange={(next) => takeParameter(String(next))}
          onClear={() => {
            setTyping(null);
            setInvalid(null);
            if (parameterName(value) !== undefined) onChange(prop.schema.default ?? (prop.widget === 'boolean' ? false : undefined));
          }}
        />
        {help}
      </div>
    );
  }

  if (prop.widget === 'boolean') {
    return (
      <div className="group/field" data-testid={`field-${id}`} data-widget={prop.widget}>
        <div className="flex items-center gap-2">
          <Widget id={id} property={prop.schema} value={value} onChange={onChange} setInvalid={setInvalid} error={error} context={context} />
          {label}
        </div>
        {help}
        {errorLine}
      </div>
    );
  }

  return (
    <div className="group/field" data-testid={`field-${id}`} data-widget={prop.widget} onBlur={touch}>
      <div className="mb-1">{label}</div>
      <Widget id={id} property={prop.schema} value={value} onChange={change} setInvalid={setInvalid} error={error} required={required} context={context} />
      {!compact && <ExploreField id={id} property={prop.schema} value={value} onChange={change} config={config} context={context} />}
      {help}
      {errorLine}
    </div>
  );
}

/** Renders a schema's properties in groups, honoring order and visibility rules. */
export function PropertyFields({ schema, config, onChange, errors, prefix, context, setInvalid, compact }: PropertyFieldsProps) {
  const { t } = useTranslation();
  const required = new Set(schema.required || []);
  const groups = groupProperties(resolveProperties(schema).filter((prop) => isVisible(prop.schema, config, schema)));
  // The wires and the node in front of this one depend on these.
  const type = context.nodeId ? context.flow?.nodes[context.nodeId]?.type : undefined;
  const outputs = context.nodeTypes.find((nodeType) => nodeType.type === type)?.outputsFrom?.property;
  const isFixed = (key: string) => !context.nodeId || (!prefix && (key === outputs || key === 'buffer'));
  const listContext = errors ? ({ ...context, errors } as WidgetContext) : context;

  return (
    <div className={compact ? 'space-y-2' : 'space-y-4'}>
      {groups.map((group) => (
        <div key={group.group || '__default'} className={compact ? 'space-y-2' : 'space-y-3'}>
          {group.group && <div className="text-2xs font-semibold uppercase tracking-wide text-faint border-b border-line pb-1">{group.group}</div>}
          {group.properties.map((prop) => {
            const id = prefix ? `${prefix}.${prop.key}` : prop.key;
            return (
              <Field
                key={id}
                prop={prop}
                id={id}
                value={config[prop.key]}
                config={config}
                onChange={(value) => onChange(prop.key, value)}
                error={errors?.[id]}
                required={required.has(prop.key)}
                context={listContext}
                setInvalid={(message) => setInvalid(id, message)}
                compact={compact}
                fixed={isFixed(prop.key)}
              />
            );
          })}
        </div>
      ))}
      {groups.length === 0 && <div className="text-xs text-muted">{t('config.noProperties')}</div>}
    </div>
  );
}
