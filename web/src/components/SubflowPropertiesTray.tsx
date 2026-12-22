import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { Subflow } from '../types/generated';
import { useFlowStore } from '../store/flowStore';
import { envFromConfig, SUBFLOW_CATEGORY } from '../lib/subflows';
import { inputClass } from './config/types';
import { SideTray } from './SideTray';
import { EnvFields, useEnvForm } from './EnvFields';

export interface SubflowPropertiesTrayProps {
  subflow: Subflow;
  onClose: () => void;
}

/** Edits the open subflow's description, palette category, color and env defaults. */
export function SubflowPropertiesTray({ subflow, onClose }: SubflowPropertiesTrayProps) {
  const { t } = useTranslation();
  const updateSubflowMeta = useFlowStore((state) => state.updateSubflowMeta);
  const [description, setDescription] = useState(subflow.description || '');
  const [category, setCategory] = useState(subflow.category || '');
  const [color, setColor] = useState(subflow.color || '');
  const env = useEnvForm(subflow.env);

  const done = () => {
    updateSubflowMeta({ description: description.trim(), category: category.trim(), color, env: envFromConfig(env.config.env) });
    onClose();
  };

  return (
    <SideTray
      title={subflow.name}
      subtitle={subflow.id}
      swatch={color}
      testId="subflow-properties"
      onClose={onClose}
      onDone={done}
      doneDisabled={!env.valid}
      dirty={env.dirty || description !== (subflow.description || '') || category !== (subflow.category || '') || color !== (subflow.color || '')}
    >
      <div>
        <label htmlFor="subflow-description" className="block text-xs font-medium text-muted mb-1">
          {t('subflow.description')}
        </label>
        <textarea id="subflow-description" className={`${inputClass} font-mono`} rows={4} value={description} onChange={(event) => setDescription(event.target.value)} />
      </div>
      <div className="flex gap-3">
        <div className="flex-1">
          <label htmlFor="subflow-category" className="block text-xs font-medium text-muted mb-1">
            {t('subflow.category')}
          </label>
          <input id="subflow-category" className={inputClass} value={category} placeholder={SUBFLOW_CATEGORY} onChange={(event) => setCategory(event.target.value)} />
        </div>
        <div>
          <label htmlFor="subflow-color" className="block text-xs font-medium text-muted mb-1">
            {t('subflow.color')}
          </label>
          <input id="subflow-color" type="color" className="h-[30px] w-12 rounded border border-line bg-panel" value={color || '#64748b'} onChange={(event) => setColor(event.target.value)} />
        </div>
      </div>
      <EnvFields label={t('subflow.envDefaults')} help={t('subflow.envHelp')} form={env} />
    </SideTray>
  );
}
