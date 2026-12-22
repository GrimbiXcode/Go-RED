import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError, fetchDeployed } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { diffFlows, isEmptyDiff } from '../lib/flowDiff';
import type { Flow } from '../types/flow';
import type { DeployedFlow } from '../types/generated';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { Dialog } from './Dialog';
import { FlowDiffView } from './FlowDiffView';

export interface ChangesDialogProps {
  flow: Flow;
  canDeploy: boolean;
  onDeploy: () => void;
  onClose: () => void;
  onPick: (nodeId: string) => void;
}

/** Shows what a deploy of the open flow would change, compared with what runs. */
export function ChangesDialog({ flow, canDeploy, onDeploy, onClose, onPick }: ChangesDialogProps) {
  const { t } = useTranslation();
  const [deployed, setDeployed] = useState<DeployedFlow | 'nothing' | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const flushSave = useFlowStore((state) => state.flushSave);
  const flowId = flow.id;

  useEffect(() => {
    let active = true;
    // Secrets are compared on the server, so it needs the latest draft.
    flushSave()
      .then(() => fetchDeployed(flowId))
      .then((result) => active && setDeployed(result))
      .catch((error) => {
        if (!active) return;
        // Nothing runs, so a deploy starts everything there is.
        if (error instanceof ApiError && error.status === 409) setDeployed('nothing');
        else setMessage(errorMessage(error));
      });
    return () => {
      active = false;
    };
  }, [flowId, flushSave]);

  const diff = useMemo(
    () =>
      deployed === 'nothing'
        ? diffFlows({ ...flow, nodes: {}, connections: [], groups: {} }, flow, nodeTypes)
        : deployed && diffFlows(deployed.flow as Flow, flow, nodeTypes, deployed.changedSecrets),
    [deployed, flow, nodeTypes]
  );
  const running = deployed === 'nothing' ? null : deployed;

  return (
    <Dialog
      title={t('diff.title', { name: flow.name })}
      onClose={onClose}
      testId="changes-dialog"
      footer={
        <button
          className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-40"
          // Timestamps have a resolution of a second; the comparison is exact.
          disabled={!canDeploy && (!diff || isEmptyDiff(diff))}
          onClick={() => {
            onDeploy();
            onClose();
          }}
        >
          {t('header.deploy')}
        </button>
      }
    >
      {message && <div className="px-4 py-3 text-sm text-muted">{message}</div>}
      {running && running.changedSubflows.length > 0 && (
        <div className="px-4 pt-3 text-xs text-warn-text">{t('diff.subflows', { names: running.changedSubflows.map((sf) => sf.name).join(', ') })}</div>
      )}
      {diff && <FlowDiffView diff={diff} nodes={{ ...(running?.flow.nodes as Flow['nodes'] | undefined), ...flow.nodes }} onPick={onPick} />}
    </Dialog>
  );
}
