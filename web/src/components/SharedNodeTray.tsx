import { useState } from 'react';
import { mayDeploy, mayDevelop, useAccessStore } from '../lib/access';
import { useTranslation } from 'react-i18next';
import type { NodePatch } from '../lib/flowDocument';
import { useFlowStore } from '../store/flowStore';
import { notify } from '../store/notificationStore';
import { OvertakenError, useSharedStore } from '../store/sharedStore';
import { removeSharedNode, sharedDeployLink } from '../store/editorActions';
import { errorMessage } from '../utils/errors';
import { NodeEditTray, type NodeScope } from './NodeEditTray';

export interface SharedNodeTrayProps {
  nodeId: string;
  onClose: () => void;
}

/** The edit tray of a config node that belongs to all flows. It stays open until the server has saved the node. */
export function SharedNodeTray({ nodeId, onClose }: SharedNodeTrayProps) {
  const { t } = useTranslation();
  const canMove = useFlowStore((state) => !!state.flow && !state.subflow);
  const developer = useAccessStore((state) => mayDevelop(state));
  const [opened, setOpened] = useState(() => useSharedStore.getState().flow?.nodes[nodeId]);
  if (!opened) return null;

  const save = async (patch: NodePatch, scope?: NodeScope) => {
    try {
      await useSharedStore.getState().saveNode(opened, patch);
    } catch (error) {
      if (!(error instanceof OvertakenError)) {
        notify('error', t('configNodes.saveFailed', { message: errorMessage(error) }));
      } else if (error.current) {
        setOpened(error.current); // saving again is a decision
        notify('warning', t('configNodes.overtaken'), 12000);
      } else {
        notify('error', t('configNodes.gone'));
      }
      return;
    }
    onClose();
    if (scope !== 'flow') {
      notify('info', t('configNodes.saved'), undefined, ...(mayDeploy(useAccessStore.getState()) ? [sharedDeployLink()] : []));
      return;
    }
    try {
      await useFlowStore.getState().moveConfigNode(nodeId, false);
      notify('success', t('configNodes.movedToFlow'));
    } catch (error) {
      notify('error', t('configNodes.moveFailed', { message: errorMessage(error) }));
    }
  };

  return (
    <NodeEditTray
      node={opened}
      scope="shared"
      canMove={canMove}
      readOnly={!developer}
      onClose={onClose}
      onSave={(patch, scope) => void save(patch, scope)}
      onDelete={() => void removeSharedNode(opened).then((removed) => removed && onClose())}
    />
  );
}
