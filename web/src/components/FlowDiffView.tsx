import { useTranslation } from 'react-i18next';
import { diffLines, isEmptyDiff, type ChangeKind, type FlowDiff, type PropertyChange } from '../lib/flowDiff';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { FlowNode, NodeConnection } from '../types/flow';

export interface FlowDiffViewProps {
  diff: FlowDiff;
  /** Names of wire ends that exist in only one of the versions. */
  nodes: Record<string, FlowNode>;
  onPick?: (nodeId: string) => void;
}

const kindClass: Record<ChangeKind, string> = {
  added: 'bg-ok-soft text-ok-text',
  removed: 'bg-danger-soft text-danger-text',
  changed: 'bg-warn-soft text-warn-text',
  moved: 'bg-sunken text-muted',
};

function show(value: unknown, t: (key: string) => string): string {
  if (value === undefined) return '–';
  if (typeof value === 'boolean') return t(value ? 'diff.yes' : 'diff.no');
  return typeof value === 'string' ? value : JSON.stringify(value, null, 2);
}

function Change({ change, label }: { change: PropertyChange; label: string }) {
  const { t } = useTranslation();
  const before = show(change.before, t);
  const after = show(change.after, t);
  return (
    <div className="mt-1.5">
      <div className="text-2xs font-medium text-muted">{label}</div>
      {change.secret ? (
        <div className="text-2xs text-faint">{t('diff.secret')}</div>
      ) : before.includes('\n') || after.includes('\n') ? (
        <pre className="mt-0.5 text-2xs font-mono bg-surface rounded p-1.5 overflow-x-auto">
          {diffLines(before, after).map((line, index) => (
            <div key={index} className={line.kind === 'added' ? 'text-ok-text' : line.kind === 'removed' ? 'text-danger-text' : 'text-faint'}>
              {line.kind === 'gap' ? '⋯' : `${{ added: '+', removed: '−', same: ' ' }[line.kind]} ${line.text}`}
            </div>
          ))}
        </pre>
      ) : (
        <div className="text-2xs font-mono break-all">
          <span className="text-danger-text">{before || '""'}</span> <span className="text-faint">→</span> <span className="text-ok-text">{after || '""'}</span>
        </div>
      )}
    </div>
  );
}

/** What differs between two versions of a flow, as a list. */
export function FlowDiffView({ diff, nodes, onPick }: FlowDiffViewProps) {
  const { t } = useTranslation();
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const typeOf = (node: FlowNode) => nodeTypes.find((type) => type.type === node.type);
  const nameOf = (id: string) => (nodes[id] ? nodes[id].name || typeOf(nodes[id])?.name || nodes[id].type : id);
  const badge = (kind: ChangeKind) => <span className={`px-1.5 py-0.5 rounded text-2xs shrink-0 ${kindClass[kind]}`}>{t(`diff.kind.${kind}`)}</span>;
  const wire = (c: NodeConnection, kind: ChangeKind) => (
    <li key={`${kind}:${c.id}`} className="flex items-center gap-2 px-4 py-1.5 text-xs text-fg">
      {badge(kind)}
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
              {badge(kind)}
              {onPick && kind !== 'removed' ? (
                <button className="text-fg hover:text-accent-text hover:underline truncate" onClick={() => onPick(node.id)}>
                  {nameOf(node.id)}
                </button>
              ) : (
                <span className="text-fg truncate">{nameOf(node.id)}</span>
              )}
              <span className="text-2xs text-faint">{typeOf(node)?.name || node.type}</span>
            </div>
            {properties.map((change) => {
              const own = ['type', 'name', 'description', 'disabled'].includes(change.property) && !(change.property in (node.config || {}));
              return (
                <Change
                  key={change.property}
                  change={change}
                  label={own ? t(`diff.property.${change.property}`) : typeOf(node)?.configSchema?.properties?.[change.property]?.label || change.property}
                />
              );
            })}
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
                {badge(kind)}
                <span className="truncate">{group.name || t('group.namePlaceholder')}</span>
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}
