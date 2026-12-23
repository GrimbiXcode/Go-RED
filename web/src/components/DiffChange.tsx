import { useTranslation } from 'react-i18next';
import { diffLines, type ChangeKind, type PropertyChange } from '../lib/flowDiff';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { FlowNode } from '../types/flow';

/** The parts the list (`FlowDiffView`) and the canvas (`FlowDiffCanvas`) of a comparison share. */

const kindClass: Record<ChangeKind, string> = {
  added: 'bg-ok-soft text-ok-text',
  removed: 'bg-danger-soft text-danger-text',
  changed: 'bg-warn-soft text-warn-text',
  moved: 'bg-sunken text-muted',
};

export function KindBadge({ kind }: { kind: ChangeKind }) {
  const { t } = useTranslation();
  return <span className={`px-1.5 py-0.5 rounded text-2xs shrink-0 ${kindClass[kind]}`}>{t(`diff.kind.${kind}`)}</span>;
}

function show(value: unknown, t: (key: string) => string): string {
  if (value === undefined) return '–';
  if (typeof value === 'boolean') return t(value ? 'diff.yes' : 'diff.no');
  return typeof value === 'string' ? value : JSON.stringify(value, null, 2);
}

/** One property with its value before and after; texts of several lines as a line diff. */
export function Change({ change, label }: { change: PropertyChange; label: string }) {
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

/** The changed properties of one node, labelled as in its edit tray. */
export function NodeChanges({ node, properties }: { node: FlowNode; properties: PropertyChange[] }) {
  const { t } = useTranslation();
  const metadata = useNodeTypesStore((state) => state.nodeTypes.find((type) => type.type === node.type));
  return (
    <>
      {properties.map((change) => {
        const own = ['type', 'name', 'description', 'disabled', 'processing'].includes(change.property) && !(change.property in (node.config || {}));
        return (
          <Change
            key={change.property}
            change={change}
            label={own ? t(`diff.property.${change.property}`) : metadata?.configSchema?.properties?.[change.property]?.label || change.property}
          />
        );
      })}
    </>
  );
}
