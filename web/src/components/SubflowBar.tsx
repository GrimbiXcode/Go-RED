import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ArrowLeft, Boxes, Minus, Plus, SlidersHorizontal } from 'lucide-react';
import type { Subflow } from '../types/generated';
import type { Flow } from '../types/flow';
import { useFlowStore } from '../store/flowStore';
import { useEditorStore } from '../store/editorStore';
import { IN_NODE, outputCount } from '../lib/subflows';

export interface SubflowBarProps {
  subflow: Subflow;
  flow: Flow;
  onBack: () => void;
}

const iconButton = 'w-6 h-6 flex items-center justify-center rounded text-muted hover:bg-surface hover:text-fg disabled:opacity-30 disabled:hover:bg-transparent';

/**
 * Shown above the canvas while a subflow is open: its name, whether it
 * has an input, how many outputs, and the properties tray. Port changes
 * are undoable; name and properties autosave like the rest.
 */
export function SubflowBar({ subflow, flow, onBack }: SubflowBarProps) {
  const { t } = useTranslation();
  const updateSubflowMeta = useFlowStore((state) => state.updateSubflowMeta);
  const setSubflowPorts = useFlowStore((state) => state.setSubflowPorts);
  const showProperties = useEditorStore((state) => state.showSubflowProperties);
  const setShowProperties = useEditorStore((state) => state.setShowSubflowProperties);
  const [name, setName] = useState(subflow.name);
  useEffect(() => setName(subflow.name), [subflow.name]);

  const hasInput = IN_NODE in flow.nodes;
  const outputs = outputCount(flow.nodes);
  const commitName = () => {
    if (name.trim() && name.trim() !== subflow.name) updateSubflowMeta({ name });
    else setName(subflow.name);
  };

  return (
    <div className="flex items-center gap-3 h-9 px-2 bg-accent-soft border-b border-line shrink-0 text-xs whitespace-nowrap overflow-x-auto" data-testid="subflow-bar">
      <button className="flex items-center gap-1 px-1.5 h-6 rounded text-muted hover:bg-surface hover:text-fg" onClick={onBack} title={t('subflow.back')} data-testid="subflow-back">
        <ArrowLeft className="w-3.5 h-3.5" aria-hidden="true" />
        <span>{t('subflow.back')}</span>
      </button>
      <span className="flex items-center gap-1 font-medium text-accent-text">
        <Boxes className="w-3.5 h-3.5" aria-hidden="true" />
        {t('subflow.editing')}
      </span>
      <input
        className="w-48 px-1.5 py-0.5 text-xs bg-panel border border-line rounded focus:outline-none focus:ring-2 focus:ring-accent"
        aria-label={t('subflow.name')}
        value={name}
        onChange={(event) => setName(event.target.value)}
        onBlur={commitName}
        onKeyDown={(event) => {
          if (event.key === 'Enter') (event.target as HTMLInputElement).blur();
          if (event.key === 'Escape') setName(subflow.name);
        }}
        data-testid="subflow-name"
      />
      <label className="flex items-center gap-1.5 text-muted">
        <input type="checkbox" className="h-3.5 w-3.5 accent-accent" checked={hasInput} onChange={(event) => setSubflowPorts(event.target.checked, outputs)} data-testid="subflow-input" />
        {t('subflow.input')}
      </label>
      <span className="flex items-center gap-1 text-muted">
        {t('subflow.outputs')}
        <button className={iconButton} onClick={() => setSubflowPorts(hasInput, outputs - 1)} disabled={outputs === 0} title={t('subflow.removeOutput')} aria-label={t('subflow.removeOutput')}>
          <Minus className="w-3.5 h-3.5" aria-hidden="true" />
        </button>
        <span className="w-4 text-center text-fg font-medium" data-testid="subflow-outputs">
          {outputs}
        </span>
        <button className={iconButton} onClick={() => setSubflowPorts(hasInput, outputs + 1)} disabled={outputs >= 32} title={t('subflow.addOutput')} aria-label={t('subflow.addOutput')} data-testid="subflow-add-output">
          <Plus className="w-3.5 h-3.5" aria-hidden="true" />
        </button>
      </span>
      <button
        className={`ml-auto flex items-center gap-1 px-2 h-6 rounded hover:bg-surface ${showProperties ? 'text-accent-text' : 'text-muted hover:text-fg'}`}
        onClick={() => setShowProperties(!showProperties)}
        data-testid="subflow-properties-toggle"
      >
        <SlidersHorizontal className="w-3.5 h-3.5" aria-hidden="true" />
        {t('subflow.properties')}
      </button>
      <span className="text-2xs text-faint hidden xl:inline">{t('subflow.noDeploy')}</span>
    </div>
  );
}
