import { useTranslation } from 'react-i18next';
import { isEmptyDiff, type ChangeKind, type FlowDiff } from '../lib/flowDiff';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { FlowNode, NodeConnection } from '../types/flow';
import { Change, KindBadge, NodeChanges } from './DiffChange';

export interface FlowDiffViewProps {
  diff: FlowDiff;
  /** Names of wire ends that exist in only one of the versions. */
  nodes: Record<string, FlowNode>;
  onPick?: (nodeId: string) => void;
}

/** What differs between two versions of a flow, as a list. */
export function FlowDiffView({ diff, nodes, onPick }: FlowDiffViewProps) {
  const { t } = useTranslation();
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const typeOf = (node: FlowNode) => nodeTypes.find((type) => type.type === node.type);
  const nameOf = (id: string) => (nodes[id] ? nodes[id].name || typeOf(nodes[id])?.name || nodes[id].type : id);
  const wire = (c: NodeConnection, kind: ChangeKind) => (
    <li key={`${kind}:${c.id}`} className="flex items-center gap-2 px-4 py-1.5 text-xs text-fg">
      <KindBadge kind={kind} />
      <span className="truncate">
        {nameOf(c.sourceNode)} → {nameOf(c.targetNode)}
      </span>
    </li>
  );
  const heading = (label: string) => <div className="px-4 pt-3 pb-1 text-2xs uppercase tracking-wide text-faint">{label}</div>;

  if (isEmptyDiff(diff)) return <div className="px-4 py-3 text-sm text-muted">{t('diff.none')}</div>;
  return (
    <div className="pb-2" data-testid="flow-diff">
      {diff.settings.length > 0 && (
        <>
          {heading(t('diff.settings'))}
          <div className="px-4">
            {diff.settings.map((change) => (
              <Change key={change.property} change={change} label={t(`diff.property.${change.property}`)} />
            ))}
          </div>
        </>
      )}
      {diff.nodes.length > 0 && heading(t('diff.nodes'))}
      <ul>
        {diff.nodes.map(({ kind, node, properties }) => (
          <li key={node.id} className="px-4 py-1.5" data-testid="diff-node" data-kind={kind}>
            <div className="flex items-center gap-2 text-xs">
              <KindBadge kind={kind} />
              {onPick && kind !== 'removed' ? (
                <button className="text-fg hover:text-accent-text hover:underline truncate" onClick={() => onPick(node.id)}>
                  {nameOf(node.id)}
                </button>
              ) : (
                <span className="text-fg truncate">{nameOf(node.id)}</span>
              )}
              <span className="text-2xs text-faint">{typeOf(node)?.name || node.type}</span>
            </div>
            <NodeChanges node={node} properties={properties} />
          </li>
        ))}
      </ul>
      {diff.wires.added.length + diff.wires.removed.length > 0 && (
        <>
          {heading(t('diff.wires'))}
          <ul>
            {diff.wires.added.map((c) => wire(c, 'added'))}
            {diff.wires.removed.map((c) => wire(c, 'removed'))}
          </ul>
        </>
      )}
      {diff.groups.length > 0 && (
        <>
          {heading(t('diff.groups'))}
          <ul>
            {diff.groups.map(({ kind, group }) => (
              <li key={group.id} className="flex items-center gap-2 px-4 py-1.5 text-xs text-fg">
                <KindBadge kind={kind} />
                <span className="truncate">{group.name || t('group.namePlaceholder')}</span>
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}
