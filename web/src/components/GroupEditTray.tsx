import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { Group } from '../types/generated';
import { useFlowStore } from '../store/flowStore';
import { envFromConfig } from '../lib/subflows';
import { inputClass } from './config/types';
import { SideTray } from './SideTray';
import { EnvFields, useEnvForm } from './EnvFields';

export interface GroupEditTrayProps {
  group: Group;
  onClose: () => void;
}

/** Edits a group's name and environment variables (one undo step on Done). */
export function GroupEditTray({ group, onClose }: GroupEditTrayProps) {
  const { t } = useTranslation();
  const updateGroup = useFlowStore((state) => state.updateGroup);
  const ungroup = useFlowStore((state) => state.ungroup);
  const [name, setName] = useState(group.name || '');
  const env = useEnvForm(group.env);

  const done = () => {
    updateGroup(group.id, { name: name.trim(), env: envFromConfig(env.config.env) });
    onClose();
  };

  return (
    <SideTray
      title={group.name || t('group.title')}
      subtitle={t('group.members', { count: group.nodes.length })}
      testId="group-config"
      onClose={onClose}
      onDone={done}
      doneDisabled={!env.valid}
      dirty={env.dirty || name !== (group.name || '')}
      footerStart={
        <button
          type="button"
          className="px-3 py-1.5 text-xs text-danger-text hover:bg-danger-soft rounded"
          onClick={() => {
            ungroup(group.id);
            onClose();
          }}
        >
          {t('group.ungroup')}
        </button>
      }
    >
      <div>
        <label htmlFor="group-name" className="block text-xs font-medium text-muted mb-1">
          {t('group.name')}
        </label>
        <input id="group-name" className={inputClass} value={name} placeholder={t('group.namePlaceholder')} onChange={(event) => setName(event.target.value)} />
      </div>
      <EnvFields label={t('group.env')} help={t('group.envHelp')} form={env} />
    </SideTray>
  );
}
