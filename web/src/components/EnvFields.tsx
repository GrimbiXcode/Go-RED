import { useCallback, useMemo, useState } from 'react';
import type { EnvVar } from '../types/generated';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { envProperty } from '../lib/subflows';
import { PropertyFields } from './config/PropertyFields';

/** Form state for an environment variable list, as the list widget edits it. */
export function useEnvForm(initial: EnvVar[] | undefined) {
  const [config, setConfig] = useState<Record<string, unknown>>(() => ({ env: (initial || []).map((v) => ({ ...v })) }));
  const [invalid, setInvalidState] = useState<Record<string, string>>({});
  const onChange = useCallback((key: string, value: unknown) => setConfig((prev) => ({ ...prev, [key]: value })), []);
  const setInvalid = useCallback((key: string, message: string | null) => {
    setInvalidState((prev) => {
      if (message === null) {
        if (!(key in prev)) return prev;
        const { [key]: _dropped, ...rest } = prev;
        return rest;
      }
      return { ...prev, [key]: message };
    });
  }, []);
  const valid = Object.keys(invalid).length === 0;
  return { config, onChange, setInvalid, valid, dirty: !valid || JSON.stringify(config.env) !== JSON.stringify(initial || []) };
}

export interface EnvFieldsProps {
  label: string;
  help: string;
  form: ReturnType<typeof useEnvForm>;
}

/** The env list of a group or subflow, rendered with the schema list widget. */
export function EnvFields({ label, help, form }: EnvFieldsProps) {
  const flow = useFlowStore((state) => state.flow);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const schema = useMemo(() => ({ properties: { env: envProperty(label, help) }, required: [] }), [label, help]);
  const context = useMemo(() => ({ flow, nodeTypes }), [flow, nodeTypes]);
  return <PropertyFields schema={schema} config={form.config} onChange={form.onChange} context={context} setInvalid={form.setInvalid} />;
}
