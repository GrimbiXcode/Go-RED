import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Trash2 } from 'lucide-react';
import { fetchConfigNodes } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { useEditorStore } from '../store/editorStore';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { ConfigNode, NodeContainer } from '../types/generated';

export interface ConfigNodesPanelProps {
  /** Opens a node of any flow or subflow in its edit tray. */
  onOpen: (container: NodeContainer, nodeId: string) => void;
}

/**
 * The Config nodes tab: the config nodes of every flow and subflow with how
 * many nodes use them. Unused ones of the open flow can be deleted (undoable).
 */
export function ConfigNodesPanel({ onOpen }: ConfigNodesPanelProps) {
  const { t } = useTranslation();
  const [nodes, setNodes] = useState<ConfigNode[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [unusedOnly, setUnusedOnly] = useState(false);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const removeNodes = useFlowStore((state) => state.removeNodes);
  const openId = useFlowStore((state) => state.flow?.id);
  // The list is the server's: reload it after every save.
  const savedVersion = useFlowStore((state) => state.savedVersion);
  const flushSave = useFlowStore((state) => state.flushSave);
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
  }, [savedVersion, openId]);

  const groups = useMemo(() => {
    const byContainer = new Map<string, { container: NodeContainer; nodes: ConfigNode[] }>();
    for (const node of nodes || []) {
      if (unusedOnly && node.usedBy.length > 0) continue;
      const key = `${node.container.kind}:${node.container.id}`;
      const group = byContainer.get(key) || { container: node.container, nodes: [] };
      group.nodes.push(node);
      byContainer.set(key, group);
    }
    return [...byContainer.values()];
  }, [nodes, unusedOnly]);

  const remove = (node: ConfigNode) => {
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
      {nodes && groups.length === 0 && <div className="px-3 py-2 text-xs text-faint">{t(unusedOnly ? 'configNodes.noneUnused' : 'configNodes.none')}</div>}
      {groups.map(({ container, nodes: list }) => (
        <section key={`${container.kind}:${container.id}`} className="border-b border-line py-1">
          <div className="px-3 py-1 text-2xs uppercase tracking-wide text-faint truncate">
            {container.kind === 'subflow' ? t('search.inSubflow', { name: container.name }) : container.name}
          </div>
          <ul>
            {list.map((node) => {
              const typeName = nodeTypes.find((type) => type.type === node.type)?.name || node.type;
              return (
                <li key={node.nodeId} className="flex items-center gap-2 px-3 py-1" data-testid="config-node">
                  <button className="flex-1 min-w-0 text-left rounded hover:text-accent-text" onClick={() => onOpen(container, node.nodeId)}>
                    <div className={`text-xs truncate ${node.disabled ? 'text-faint line-through' : 'text-fg'}`}>{node.name || typeName}</div>
                    <div className="text-2xs text-faint truncate">{typeName}</div>
                  </button>
                  {node.usedBy.length > 0 ? (
                    <button className="text-2xs text-accent-text hover:underline shrink-0" onClick={() => openSearch(`uses:${node.nodeId}`)}>
                      {t('configNodes.usedBy', { count: node.usedBy.length })}
                    </button>
                  ) : (
                    <span className="text-2xs text-warn-text shrink-0">{t('configNodes.unused')}</span>
                  )}
                  {node.usedBy.length === 0 && container.id === openId && (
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
