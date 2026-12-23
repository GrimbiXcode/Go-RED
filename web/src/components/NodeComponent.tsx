import type { NodeProps } from '@xyflow/react';
import { useTranslation } from 'react-i18next';
import { NodeShell } from './NodeShell';
import { NodeHandles } from './NodeHandles';
import { NodeIcon } from './CategoryIcon';
import { EndpointLock } from './EndpointLock';
import { useRuntimeStore, selectNodeStatus } from '../store/runtimeStore';
import type { CanvasNode } from './canvasTypes';

export function NodeComponent({ id, data, selected }: NodeProps<CanvasNode>) {
  const { label, node, metadata, outputs, flowId, missing } = data;
  const { t } = useTranslation();
  const category = metadata?.category || 'custom';
  const status = useRuntimeStore(selectNodeStatus(flowId, id));

  return (
    <NodeShell
      category={category}
      label={label}
      icon={<NodeIcon icon={metadata?.icon} category={category} className="w-4 h-4 shrink-0" />}
      selected={selected}
      status={status}
      color={metadata?.color}
      disabled={node.disabled}
      action={<EndpointLock node={node} metadata={metadata} />}
      missing={missing || metadata?.blocked}
      title={missing ? t('canvas.missingType', { type: node.type }) : metadata?.blocked ? t('canvas.blockedType') : metadata?.description || `Node: ${metadata?.name || node.type}`}
    >
      <NodeHandles inputPorts={missing ? [{ id: 'input', name: '', description: '', required: false }] : metadata?.inputs || []} outputPorts={outputs} />
    </NodeShell>
  );
}
