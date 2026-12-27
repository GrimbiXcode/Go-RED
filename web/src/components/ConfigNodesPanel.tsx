import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Trash2 } from 'lucide-react';
import { fetchConfigNodes } from '../utils/api';
import { mayDeploy, useAccessStore } from '../lib/access';
import { errorMessage } from '../utils/errors';
import { useEditorStore } from '../store/editorStore';
import { useFlowStore } from '../store/flowStore';
import { notify } from '../store/notificationStore';
import { deploySharedNodes, removeSharedNode } from '../store/editorActions';
import { selectSharedModified, SHARED_FLOW_ID, useSharedStore } from '../store/sharedStore';
import { containerName } from '../lib/configNodes';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { useRuntimeStore } from '../store/runtimeStore';
import type { ConfigNode, NodeContainer } from '../types/generated';

export interface ConfigNodesPanelProps {
  /** Opens a node of any flow or subflow in its edit tray. */
  onOpen: (container: NodeContainer, nodeId: string) => void;
}

const SHARED: NodeContainer = { kind: 'shared', id: SHARED_FLOW_ID, name: '' };

/**
 * The Config nodes tab: the config nodes of all flows, then those of every
 * flow and subflow, with how many nodes use them. Unused ones of the open flow
 * can be deleted (undoable). The shared ones are added, deployed and deleted
 * here, because they are on no canvas.
 */
export function ConfigNodesPanel({ onOpen }: ConfigNodesPanelProps) {
  const { t } = useTranslation();
  const [nodes, setNodes] = useState<ConfigNode[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [unusedOnly, setUnusedOnly] = useState(false);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const deployerOfAll = useAccessStore((state) => mayDeploy(state));
  const removeNodes = useFlowStore((state) => state.removeNodes);
  const openId = useFlowStore((state) => state.flow?.id);
  // The list is the server's: reload it after every save.
  const savedVersion = useFlowStore((state) => state.savedVersion);
  const flushSave = useFlowStore((state) => state.flushSave);
  // The open flow reports its status live; the list has that of the others.
  const liveStatus = useRuntimeStore((state) => (openId ? state.nodeStatus[openId] : undefined));
  const shared = useSharedStore((state) => state.flow);
  const sharedModified = useSharedStore(selectSharedModified);
  const openSharedConfig = useEditorStore((state) => state.openSharedConfig);
  const openSearch = useEditorStore((state) => state.openSearch);

  useEffect(() => {
    let active = true;
    fetchConfigNodes()
      .then((list) => {
        if (!active) return;
        setNodes(list);
        setError(null);
      })
      .catch((reason) => active && setError(errorMessage(reason)));
    return () => {
      active = false;
    };
  }, [savedVersion, openId, shared]);

  const groups = useMemo(() => {
    const byContainer = new Map<string, { container: NodeContainer; nodes: ConfigNode[] }>([[`shared:${SHARED_FLOW_ID}`, { container: SHARED, nodes: [] }]]);
    for (const node of nodes || []) {
      if (unusedOnly && node.usedBy.length > 0) continue;
      const key = `${node.container.kind}:${node.container.id}`;
      const group = byContainer.get(key) || { container: node.container, nodes: [] };
      group.nodes.push(node);
      byContainer.set(key, group);
    }
    return [...byContainer.values()];
  }, [nodes, unusedOnly]);

  const configTypes = useMemo(() => nodeTypes.filter((type) => type.category === 'config').sort((a, b) => a.name.localeCompare(b.name)), [nodeTypes]);

  const addShared = async (type: string) => {
    try {
      openSharedConfig(await useSharedStore.getState().addNode(type));
    } catch (reason) {
      notify('error', t('configNodes.saveFailed', { message: errorMessage(reason) }));
    }
  };

  const remove = (node: ConfigNode) => {
    if (node.container.kind === 'shared') {
      void removeSharedNode({ id: node.nodeId, type: node.type, name: node.name });
      return;
    }
    removeNodes([node.nodeId]);
    void flushSave();
  };

  return (
    <div data-testid="config-nodes">
      <div className="flex items-center justify-between gap-2 px-3 py-2 bg-surface border-b border-line">
        <h4 className="text-xs font-semibold text-fg">{t('configNodes.title')}</h4>
        <label className="flex items-center gap-1.5 text-2xs text-muted">
          <input type="checkbox" className="h-3.5 w-3.5 accent-accent" checked={unusedOnly} onChange={(event) => setUnusedOnly(event.target.checked)} />
          {t('configNodes.unusedOnly')}
        </label>
      </div>
      {error && <div className="px-3 py-2 text-xs text-danger-text">{error}</div>}
      {nodes && groups.every((group) => group.nodes.length === 0) && <div className="px-3 py-2 text-xs text-faint">{t(unusedOnly ? 'configNodes.noneUnused' : 'configNodes.none')}</div>}
      {groups.map(({ container, nodes: list }) => (
        <section key={`${container.kind}:${container.id}`} className="border-b border-line py-1">
          <div className="flex items-center gap-2 px-3 py-1">
            <span className="flex-1 min-w-0 text-2xs uppercase tracking-wide text-faint truncate">{containerName(container)}</span>
            {container.kind === 'shared' && sharedModified && deployerOfAll && (
              <button className="text-2xs text-accent-text hover:underline shrink-0" onClick={() => void deploySharedNodes()} data-testid="deploy-shared">
                {t('header.deploy')}
              </button>
            )}
            {container.kind === 'shared' && (
              <select
                className="max-w-[45%] px-1 py-0.5 text-2xs border border-line rounded bg-panel text-fg"
                value=""
                onChange={(event) => void addShared(event.target.value)}
                aria-label={`${t('configNodes.addShared')} (${t('configNodes.shared')})`}
                data-testid="add-shared"
              >
                <option value="">{t('configNodes.addShared')}</option>
                {configTypes.map((type) => (
                  <option key={type.type} value={type.type}>
                    {type.name}
                  </option>
                ))}
              </select>
            )}
          </div>
          {container.kind === 'shared' && nodes && !nodes.some((node) => node.container.kind === 'shared') && <p className="px-3 pb-1 text-2xs text-faint">{t('configNodes.sharedEmpty')}</p>}
          <ul>
            {list.map((node) => {
              const typeName = nodeTypes.find((type) => type.type === node.type)?.name || node.type;
              const status = container.kind === 'flow' && container.id === openId ? liveStatus?.[node.nodeId] : node.status;
              return (
                <li key={node.nodeId} className="flex items-center gap-2 px-3 py-1" data-testid="config-node">
                  <button className="flex-1 min-w-0 text-left rounded hover:text-accent-text" onClick={() => onOpen(container, node.nodeId)}>
                    <div className={`text-xs truncate ${node.disabled ? 'text-faint line-through' : 'text-fg'}`}>{node.name || typeName}</div>
                    <div className="text-2xs text-faint truncate">
                      {typeName}
                      {node.changed && <span className="text-warn-text"> · {t('configNodes.changed')}</span>}
                    </div>
                    {status?.text && (
                      <div className={`text-2xs truncate ${status.fill === 'red' ? 'text-danger-text' : status.fill === 'yellow' ? 'text-warn-text' : 'text-muted'}`} title={status.text} data-testid="config-node-status">
                        {status.text}
                      </div>
                    )}
                  </button>
                  {node.usedBy.length > 0 ? (
                    <button className="text-2xs text-accent-text hover:underline shrink-0" onClick={() => openSearch(`uses:${node.nodeId}`)} title={node.usedIn?.map((use) => containerName(use.container)).join(', ')}>
                      {t('configNodes.usedBy', { count: node.usedBy.length })}
                      {node.usedIn && ` ${t('configNodes.flowCount', { count: node.usedIn.length })}`}
                    </button>
                  ) : (
                    <span className="text-2xs text-warn-text shrink-0">{t('configNodes.unused')}</span>
                  )}
                  {(container.kind === 'shared' || (node.usedBy.length === 0 && container.id === openId)) && (
                    <button className="p-1 rounded text-faint hover:text-danger-text" onClick={() => remove(node)} aria-label={t('configNodes.delete', { name: node.name || typeName })}>
                      <Trash2 className="w-3.5 h-3.5" aria-hidden="true" />
                    </button>
                  )}
                </li>
              );
            })}
          </ul>
        </section>
      ))}
    </div>
  );
}
