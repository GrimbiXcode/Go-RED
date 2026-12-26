import { useCallback, useEffect, useMemo, useRef, useState, type ComponentType } from 'react';
import { useTranslation } from 'react-i18next';
import { optionsOf } from '../../schema/properties';
import type { Widget } from '../../schema/properties';
import { CodeEditor, type CodeLanguage } from './CodeEditor';
import { TypedInputWidget } from './TypedInputWidget';
import { ListWidget } from './ListWidget';
import { fieldClass, smallButtonClass, type WidgetProps } from './types';
import { formatWeekdays, parseWeekdays } from '../../lib/weekdays';
import { fetchDashboards, fetchLinkTargets, fetchPoints, fetchSecretNames } from '../../utils/api';
import { useFlowStore } from '../../store/flowStore';
import { notify } from '../../store/notificationStore';
import { useSharedStore } from '../../store/sharedStore';
import type { FlowNode } from '../../types/flow';
import { errorMessage } from '../../utils/errors';
import type { DashboardSummary, LinkTarget } from '../../types/generated';

function TextWidget({ id, property, value, onChange, error }: WidgetProps) {
  return (
    <input
      id={id}
      type="text"
      className={fieldClass(error)}
      value={value === undefined || value === null ? '' : String(value)}
      onChange={(event) => onChange(event.target.value)}
      placeholder={property.placeholder || (property.default != null && property.default !== '' ? String(property.default) : '')}
    />
  );
}

function TextareaWidget({ id, property, value, onChange, error }: WidgetProps) {
  return (
    <textarea
      id={id}
      className={fieldClass(error)}
      rows={4}
      value={value === undefined || value === null ? '' : String(value)}
      onChange={(event) => onChange(event.target.value)}
      placeholder={property.placeholder || ''}
    />
  );
}

function NumberWidget({ id, property, value, onChange, error }: WidgetProps) {
  return (
    <input
      id={id}
      type="number"
      className={fieldClass(error)}
      value={typeof value === 'number' && !Number.isNaN(value) ? value : ''}
      onChange={(event) => onChange(event.target.value === '' ? undefined : Number(event.target.value))}
      min={property.min ?? undefined}
      max={property.max ?? undefined}
      placeholder={property.placeholder || (property.default != null ? String(property.default) : '')}
    />
  );
}

function BooleanWidget({ id, value, onChange }: WidgetProps) {
  return <input id={id} type="checkbox" className="h-4 w-4 accent-accent" checked={!!value} onChange={(event) => onChange(event.target.checked)} />;
}

function SelectWidget({ id, property, value, onChange, error }: WidgetProps) {
  const options = useMemo(() => optionsOf(property), [property]);
  const current = value === undefined || value === null ? '' : String(value);
  const known = options.some((option) => option.value === current);
  return (
    <select id={id} className={fieldClass(error)} value={current} onChange={(event) => onChange(event.target.value)}>
      {!known && <option value={current}>{current}</option>}
      {options.map((option) => (
        <option key={option.value} value={option.value}>
          {option.label}
        </option>
      ))}
    </select>
  );
}

/** The server returns a stored secret as this marker and keeps the secret when it comes back unchanged. */
export const SECRET_PLACEHOLDER = '__PWRD__';

/** A secret of the server, by name: not secret itself, so the server returns it as it is. */
const SECRET_REFERENCE = /^\$\{secret:([A-Za-z0-9][A-Za-z0-9._-]*)\}$/;

function CredentialWidget({ id, property, value, onChange, error }: WidgetProps) {
  const { t } = useTranslation();
  const [show, setShow] = useState(false);
  const [names, setNames] = useState<string[]>([]);
  useEffect(() => {
    let active = true;
    fetchSecretNames()
      .then((list) => active && setNames(list))
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);
  const reference = SECRET_REFERENCE.exec(typeof value === 'string' ? value : '')?.[1] ?? '';
  const source = (names.length > 0 || reference !== '') && (
    <select
      id={reference ? id : undefined}
      className={fieldClass(reference ? error : undefined)}
      aria-label={reference ? undefined : t('widgets.secretSource')}
      value={reference}
      onChange={(event) => onChange(event.target.value ? `\${secret:${event.target.value}}` : '')}
    >
      <option value="">{t('widgets.secretTyped')}</option>
      {reference !== '' && !names.includes(reference) && <option value={reference}>{t('widgets.secretMissing', { name: reference })}</option>}
      {names.map((name) => (
        <option key={name} value={name}>
          {t('widgets.secretOfServer', { name })}
        </option>
      ))}
    </select>
  );
  // A stored secret is never sent to the editor: the field stays empty and
  // says so; typing replaces the secret, clearing the field removes it.
  const stored = value === SECRET_PLACEHOLDER;
  const shown = stored || value === undefined || value === null ? '' : String(value);
  const placeholder = stored ? t('widgets.secretStored') : property.placeholder || '';
  // A multi-line secret (a PEM key) needs a textarea, which has no password
  // type: hidden, its characters are drawn as discs.
  const field = property.multiline ? (
    <textarea
      id={id}
      className={`${fieldClass(error)} font-mono ${show ? '' : '[-webkit-text-security:disc]'}`}
      rows={4}
      value={shown}
      onChange={(event) => onChange(event.target.value)}
      placeholder={placeholder}
      autoComplete="off"
      spellCheck={false}
      data-masked={show ? undefined : 'true'}
    />
  ) : (
    <input
      id={id}
      type={show ? 'text' : 'password'}
      className={fieldClass(error)}
      value={shown}
      onChange={(event) => onChange(event.target.value)}
      placeholder={placeholder}
      autoComplete="off"
    />
  );
  if (reference) {
    return source;
  }
  return (
    <div className="space-y-1">
      <div className="flex gap-1">
        {field}
        <button type="button" className={smallButtonClass} onClick={() => setShow((s) => !s)} aria-label={show ? t('widgets.hide') : t('widgets.show')}>
          {show ? '🙈' : '👁'}
        </button>
      </div>
      {source}
    </div>
  );
}

const UNIT_FACTORS: Record<string, number> = { ms: 1, s: 1000, min: 60_000, h: 3_600_000 };
const UNITS = ['ms', 's', 'min', 'h'];

function bestUnit(ms: number, stored: string): string {
  if (!ms) return stored === 'ms' ? 's' : stored;
  for (const unit of [...UNITS].reverse()) {
    if (ms % UNIT_FACTORS[unit] === 0) return unit;
  }
  return 'ms';
}

/** Number plus a unit picker; the value is stored in the schema's unit (ms, s or min). */
function DurationWidget({ id, property, value, onChange, error }: WidgetProps) {
  const { t } = useTranslation();
  const storedUnit = property.unit === 's' || property.unit === 'min' ? property.unit : 'ms';
  const storedMs = typeof value === 'number' && !Number.isNaN(value) ? value * UNIT_FACTORS[storedUnit] : undefined;
  const [unit, setUnit] = useState(() => bestUnit(storedMs ?? 0, storedUnit));
  const shown = storedMs === undefined ? '' : storedMs / UNIT_FACTORS[unit];

  const emit = (amount: string, nextUnit: string) => {
    if (amount === '') {
      onChange(undefined);
      return;
    }
    const ms = Number(amount) * UNIT_FACTORS[nextUnit];
    onChange(ms / UNIT_FACTORS[storedUnit]);
  };

  return (
    <div className="flex gap-1" data-testid={`duration-${id}`}>
      <input id={id} type="number" className={fieldClass(error)} value={shown} min={0} onChange={(event) => emit(event.target.value, unit)} placeholder={property.placeholder || ''} />
      <select
        className={`${fieldClass(error)} !w-auto shrink-0`}
        value={unit}
        aria-label={t('widgets.unit')}
        onChange={(event) => {
          setUnit(event.target.value);
          if (shown !== '') emit(String(shown), event.target.value);
        }}
      >
        {UNITS.map((u) => (
          <option key={u} value={u}>
            {t(`widgets.units.${u}`)}
          </option>
        ))}
      </select>
    </div>
  );
}

function StringListWidget({ id, property, value, onChange, error }: WidgetProps) {
  const { t } = useTranslation();
  const items = Array.isArray(value) ? value.map((item) => String(item)) : [];
  const update = (next: string[]) => onChange(next);
  return (
    <div className="space-y-1" data-testid={`string-list-${id}`}>
      {items.map((item, index) => (
        <div key={index} className="flex gap-1">
          <input
            id={index === 0 ? id : undefined}
            type="text"
            className={fieldClass(error)}
            value={item}
            placeholder={property.placeholder || ''}
            onChange={(event) => update(items.map((it, i) => (i === index ? event.target.value : it)))}
          />
          <button type="button" className={smallButtonClass} onClick={() => update(items.filter((_, i) => i !== index))} aria-label={t('widgets.remove')}>
            ✕
          </button>
        </div>
      ))}
      <button type="button" className="text-xs text-accent-text hover:underline" onClick={() => update([...items, ''])}>
        + {t('widgets.add')}
      </button>
    </div>
  );
}

interface Pair {
  key: string;
  value: string;
}

/** Editable map[string]string; rows with an empty key are kept locally but not stored. */
function KeyValueWidget({ id, value, onChange, error }: WidgetProps) {
  const { t } = useTranslation();
  const [rows, setRows] = useState<Pair[]>(() =>
    value && typeof value === 'object' ? Object.entries(value as Record<string, unknown>).map(([key, v]) => ({ key, value: String(v ?? '') })) : []
  );

  const update = (next: Pair[]) => {
    setRows(next);
    const object: Record<string, string> = {};
    for (const row of next) if (row.key.trim() !== '') object[row.key] = row.value;
    onChange(object);
  };

  return (
    <div className="space-y-1" data-testid={`key-value-${id}`}>
      {rows.map((row, index) => (
        <div key={index} className="flex gap-1">
          <input
            id={index === 0 ? id : undefined}
            type="text"
            className={fieldClass(error)}
            value={row.key}
            placeholder={t('widgets.key')}
            onChange={(event) => update(rows.map((r, i) => (i === index ? { ...r, key: event.target.value } : r)))}
          />
          <input
            type="text"
            className={fieldClass(error)}
            value={row.value}
            placeholder={t('widgets.value')}
            onChange={(event) => update(rows.map((r, i) => (i === index ? { ...r, value: event.target.value } : r)))}
          />
          <button type="button" className={smallButtonClass} onClick={() => update(rows.filter((_, i) => i !== index))} aria-label={t('widgets.remove')}>
            ✕
          </button>
        </div>
      ))}
      <button type="button" className="text-xs text-accent-text hover:underline" onClick={() => update([...rows, { key: '', value: '' }])}>
        + {t('widgets.add')}
      </button>
    </div>
  );
}

/** Picks another node of the open flow (config nodes, link targets, scopes). */
interface NodeCandidate {
  id: string;
  label: string;
  /** Where it is: the other flow's name, for targets across flows, or "All flows"; absent for nodes of the open flow. */
  group?: string;
}

/** Link In nodes of the other flows, loaded when a property allows targets across flows. */
function useCrossFlowTargets(enabled: boolean, ownFlowId: string | undefined): NodeCandidate[] {
  const [targets, setTargets] = useState<LinkTarget[]>([]);
  useEffect(() => {
    if (!enabled) return;
    let active = true;
    fetchLinkTargets()
      .then((list) => active && setTargets(list))
      .catch(() => active && setTargets([]));
    return () => {
      active = false;
    };
  }, [enabled]);
  return useMemo(
    () =>
      targets
        .filter((target) => target.flowId !== ownFlowId)
        .map((target) => ({
          id: `${target.flowId}:${target.nodeId}`,
          label: target.name || target.nodeId.slice(0, 8),
          group: target.flowName || target.flowId,
        })),
    [targets, ownFlowId],
  );
}

function NodeSelectWidget({ id, property, value, onChange, error, required, context }: WidgetProps) {
  const { t } = useTranslation();
  const sharedNodes = useSharedStore((state) => state.flow?.nodes);
  const [local, shared] = useMemo<[NodeCandidate[], NodeCandidate[]]>(() => {
    const own = context.flow?.nodes || {};
    const types = property.nodeTypes || [];
    const candidatesOf = (nodes: FlowNode[], group?: string) =>
      nodes
        .filter((node) => node.id !== context.nodeId && (types.length === 0 || types.includes(node.type)))
        .map((node) => {
          const typeName = context.nodeTypes.find((nt) => nt.type === node.type)?.name || node.type;
          return { id: node.id, label: node.name ? `${node.name} (${typeName})` : `${typeName} · ${node.id.slice(0, 8)}`, group };
        })
        .sort((a, b) => a.label.localeCompare(b.label));
    // A flow's own node hides a shared one with the same id.
    const others = context.shared || types.length === 0 ? [] : Object.values(sharedNodes || {}).filter((node) => !own[node.id]);
    return [candidatesOf(Object.values(own)), candidatesOf(others, t('configNodes.shared'))];
  }, [context.flow, context.shared, context.nodeId, context.nodeTypes, property.nodeTypes, sharedNodes, t]);
  const remote = useCrossFlowTargets(Boolean(property.crossFlow), context.flow?.id);
  const candidates = useMemo(() => [...local, ...shared, ...remote], [local, shared, remote]);
  const groups = useMemo(() => {
    const byFlow = new Map<string, NodeCandidate[]>(shared.length > 0 ? [[t('configNodes.shared'), shared]] : []);
    for (const candidate of remote) {
      const group = candidate.group || '';
      byFlow.set(group, [...(byFlow.get(group) || []), candidate]);
    }
    return [...byFlow.entries()];
  }, [shared, remote, t]);

  const addConfigNode = (type: string) => {
    if (context.shared) {
      useSharedStore
        .getState()
        .addNode(type)
        .then(onChange)
        .catch((error) => notify('error', t('configNodes.saveFailed', { message: errorMessage(error) })));
      return;
    }
    const own = context.flow?.nodes[context.nodeId ?? '']?.position ?? { x: 0, y: 0 };
    const added = useFlowStore.getState().addNode(type, { x: own.x, y: own.y + 80 });
    if (added) onChange(added);
  };

  const current = value === undefined || value === null ? '' : Array.isArray(value) ? String(value[0] ?? '') : String(value);
  const only = required && !property.multiple && candidates.length === 1 ? candidates[0].id : '';
  useEffect(() => {
    if (only && current === '') onChange(only);
    // Only when the choice becomes the only one, not after every change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [only]);

  if (property.multiple) {
    const selected = new Set(Array.isArray(value) ? value.map(String) : []);
    return (
      <div className="space-y-1 max-h-40 overflow-y-auto border border-line rounded p-2" data-testid={`node-select-${id}`}>
        {candidates.length === 0 && <div className="text-xs text-faint">{t('widgets.noNodes')}</div>}
        {candidates.map((candidate) => (
          <label key={candidate.id} className="flex items-center gap-2 text-xs text-fg">
            <input
              type="checkbox"
              className="h-3.5 w-3.5 accent-accent"
              checked={selected.has(candidate.id)}
              onChange={(event) => {
                const next = new Set(selected);
                if (event.target.checked) next.add(candidate.id);
                else next.delete(candidate.id);
                // Keep targets that are not listed (a flow not loaded yet) instead of dropping them.
                const unknown = [...next].filter((selectedId) => !candidates.some((c) => c.id === selectedId));
                onChange([...candidates.filter((c) => next.has(c.id)).map((c) => c.id), ...unknown]);
              }}
            />
            <span className="truncate">{shared.includes(candidate) ? `${candidate.label} · ${candidate.group}` : candidate.group ? t('widgets.inFlow', { node: candidate.label, flow: candidate.group }) : candidate.label}</span>
          </label>
        ))}
      </div>
    );
  }

  const known = current === '' || candidates.some((c) => c.id === current);
  const renderOption = (candidate: NodeCandidate) => (
    <option key={candidate.id} value={candidate.id}>
      {candidate.label}
    </option>
  );
  // A config node (broker, database, port) that does not exist yet is added from here.
  const missing = local.length + shared.length === 0 ? context.nodeTypes.filter((type) => type.category === 'config' && property.nodeTypes?.includes(type.type)) : [];
  if (missing.length > 0 && current === '') {
    return (
      <div className="flex flex-wrap gap-x-3 gap-y-1" data-testid={`node-select-${id}`}>
        {missing.map((type, index) => (
          <button key={type.type} id={index === 0 ? id : undefined} type="button" className="text-xs text-accent-text hover:underline" onClick={() => addConfigNode(type.type)}>
            + {t('widgets.addNode', { type: type.name })}
          </button>
        ))}
      </div>
    );
  }
  return (
    <select id={id} className={fieldClass(error)} value={current} onChange={(event) => onChange(event.target.value)} data-testid={`node-select-${id}`}>
      <option value="">{required ? t('widgets.choose') : t('widgets.none')}</option>
      {!known && <option value={current}>{current}</option>}
      {groups.length > 0 ? (
        <>
          {local.length > 0 && <optgroup label={t('widgets.thisFlow')}>{local.map(renderOption)}</optgroup>}
          {groups.map(([flow, items]) => (
            <optgroup key={flow} label={flow}>
              {items.map(renderOption)}
            </optgroup>
          ))}
        </>
      ) : (
        local.map(renderOption)
      )}
    </select>
  );
}

function CodeWidget({ id, property, value, onChange }: WidgetProps) {
  const language = (property.language || 'text') as CodeLanguage;
  return <CodeEditor id={id} language={language} value={value === undefined || value === null ? '' : String(value)} onChange={onChange} placeholder={property.placeholder} aria-label={property.label || id} />;
}

/**
 * Reports a problem of the text being typed. setInvalid is a new function
 * on every render, so the problem is only withdrawn when the widget goes.
 */
function useInvalid(setInvalid: WidgetProps['setInvalid']): WidgetProps['setInvalid'] {
  const latest = useRef(setInvalid);
  latest.current = setInvalid;
  useEffect(() => () => latest.current(null), []);
  return useCallback((message) => latest.current(message), []);
}

/** Time of day, stored as "HH:MM". */
function TimeWidget({ id, value, onChange, error }: WidgetProps) {
  const [hours, minutes] = String(value ?? '').split(':');
  const shown = minutes === undefined ? '' : `${hours.padStart(2, '0')}:${minutes}`;
  return <input id={id} type="time" className={`${fieldClass(error)} !w-32`} value={shown} onChange={(event) => onChange(event.target.value)} />;
}

/** A dashboard by its name; "" stands for all of them. */
function DashboardWidget({ id, value, onChange, error }: WidgetProps) {
  const { t } = useTranslation();
  const [dashboards, setDashboards] = useState<DashboardSummary[]>([]);
  useEffect(() => {
    let active = true;
    fetchDashboards()
      .then((list) => active && setDashboards(list))
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);
  const current = value === undefined || value === null ? '' : String(value);
  return (
    <select id={id} className={fieldClass(error)} value={current} onChange={(event) => onChange(event.target.value)}>
      <option value="">{t('widgets.allDashboards')}</option>
      {current !== '' && !dashboards.some((dashboard) => dashboard.id === current) && <option value={current}>{current}</option>}
      {dashboards.map((dashboard) => (
        <option key={dashboard.id} value={dashboard.id}>
          {dashboard.name || dashboard.id}
        </option>
      ))}
    </select>
  );
}

/** The path of a data point: a new one is typed, an existing one is suggested. */
function PointWidget({ id, property, value, onChange, error }: WidgetProps) {
  const [paths, setPaths] = useState<string[]>([]);
  useEffect(() => {
    let active = true;
    fetchPoints()
      .then((list) => active && setPaths(list.map((point) => point.path)))
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);
  return (
    <>
      <input
        id={id}
        type="text"
        list={`${id}-points`}
        autoComplete="off"
        className={fieldClass(error)}
        value={value === undefined || value === null ? '' : String(value)}
        onChange={(event) => onChange(event.target.value)}
        placeholder={property.placeholder || ''}
      />
      <datalist id={`${id}-points`}>
        {paths.map((path) => (
          <option key={path} value={path} />
        ))}
      </datalist>
    </>
  );
}

const MONDAY_FIRST = [1, 2, 3, 4, 5, 6, 0];

/** Weekday checkboxes over a cron list; a list they cannot show ("1#2") is edited as text. */
function WeekdaysWidget({ id, property, value, onChange, setInvalid, error, context }: WidgetProps) {
  const { t, i18n } = useTranslation();
  const report = useInvalid(setInvalid);
  const [none, setNone] = useState(false);
  const days = parseWeekdays(String(value ?? ''));
  const names = useMemo(() => {
    const short = new Intl.DateTimeFormat(i18n.language, { weekday: 'short', timeZone: 'UTC' });
    // 2023-01-01 was a Sunday.
    return [0, 1, 2, 3, 4, 5, 6].map((day) => short.format(new Date(Date.UTC(2023, 0, 1 + day))));
  }, [i18n.language]);
  if (!days) return <TextWidget id={id} property={property} value={value} onChange={onChange} setInvalid={setInvalid} error={error} context={context} />;
  const selected = none ? new Set<number>() : days;
  const toggle = (day: number, on: boolean) => {
    const next = new Set(selected);
    if (on) next.add(day);
    else next.delete(day);
    // An empty list would mean every day.
    setNone(next.size === 0);
    report(next.size === 0 ? t('widgets.noWeekday') : null);
    if (next.size > 0) onChange(formatWeekdays(next));
  };
  return (
    <div data-testid={`weekdays-${id}`}>
      <div className="flex flex-wrap gap-x-3 gap-y-1">
        {MONDAY_FIRST.map((day, index) => (
          <label key={day} className="flex items-center gap-1 text-xs text-fg">
            <input
              id={index === 0 ? id : undefined}
              type="checkbox"
              className="h-3.5 w-3.5 accent-accent"
              checked={selected.has(day)}
              onChange={(event) => toggle(day, event.target.checked)}
            />
            {names[day]}
          </label>
        ))}
      </div>
      {none && <div className="mt-1 text-2xs text-danger-text">{t('widgets.noWeekday')}</div>}
    </div>
  );
}

/** JSON editor for a whole object or array; the parsed value is stored, parse errors block Done. */
function JsonWidget({ id, property, value, onChange, setInvalid }: WidgetProps) {
  const { t } = useTranslation();
  const [text, setText] = useState(() => (value === undefined ? '' : JSON.stringify(value, null, 2)));

  const report = useInvalid(setInvalid);

  const handleChange = (next: string) => {
    setText(next);
    if (next.trim() === '') {
      report(null);
      onChange(undefined);
      return;
    }
    try {
      onChange(JSON.parse(next));
      report(null);
    } catch {
      report(t('validation.json'));
    }
  };

  return <CodeEditor id={id} language="json" value={text} onChange={handleChange} placeholder={property.placeholder || (property.type === 'array' ? '[]' : '{}')} minHeight="5rem" aria-label={property.label || id} />;
}

export const widgetRegistry: Record<Widget, ComponentType<WidgetProps>> = {
  text: TextWidget,
  textarea: TextareaWidget,
  number: NumberWidget,
  boolean: BooleanWidget,
  select: SelectWidget,
  typedInput: TypedInputWidget,
  code: CodeWidget,
  list: ListWidget,
  keyValue: KeyValueWidget,
  credential: CredentialWidget,
  duration: DurationWidget,
  json: JsonWidget,
  stringList: StringListWidget,
  nodeSelect: NodeSelectWidget,
  time: TimeWidget,
  weekdays: WeekdaysWidget,
  dashboard: DashboardWidget,
  point: PointWidget,
};
