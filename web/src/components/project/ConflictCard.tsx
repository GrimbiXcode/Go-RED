import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, ChevronRight, Pencil } from 'lucide-react';
import { diffFlows, diffLines, type DiffLine, type FlowVersion } from '../../lib/flowDiff';
import { conflictPlace, conflictPlaces, conflictSchema, conflictValue, joinHunks, type Decision } from '../../lib/project';
import { useNodeTypesStore } from '../../store/nodeTypesStore';
import type { FlowNode } from '../../types/flow';
import type { ProjectConflict } from '../../types/generated';
import { CodeEditor, type CodeLanguage } from '../config/CodeEditor';
import { NodeChanges } from '../DiffChange';
import { FlowDiffView } from '../FlowDiffView';
import { HunkPicker } from './HunkPicker';

export interface ConflictCardProps {
  conflict: ProjectConflict;
  /** What the two sides are called. */
  sides: { ours: string; theirs: string };
  resolution?: Decision;
  onChange: (resolution: Decision) => void;
  disabled?: boolean;
}

type SideKey = 'ours' | 'theirs';

/** The lines of one side; those the other one does not have are marked. */
function Lines({ lines, side }: { lines: DiffLine[]; side: SideKey }) {
  const mine = side === 'ours' ? 'removed' : 'added';
  return (
    <pre className="text-2xs font-mono overflow-x-auto max-h-72">
      {lines
        .filter((line) => line.kind === 'same' || line.kind === 'gap' || line.kind === mine)
        .map((line, index) => (
          <div key={index} className={`px-1 min-w-max ${line.kind === mine ? 'bg-warn-soft text-warn-text' : line.kind === 'gap' ? 'text-faint' : 'text-muted'}`}>
            {line.kind === 'gap' ? '⋯' : line.text || ' '}
          </div>
        ))}
    </pre>
  );
}

const isNode = (value: unknown): value is FlowNode => !!value && typeof value === 'object' && 'type' in value && 'position' in value;
const isFlow = (value: unknown): value is FlowVersion => !!value && typeof value === 'object' && 'nodes' in value && Array.isArray((value as FlowVersion).connections);

/** What the side that keeps an item changed in it. */
function KeptChanges({ base, kept }: { base: unknown; kept: unknown }) {
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  if (isNode(base) && isNode(kept)) {
    const version = (node: FlowNode): FlowVersion => ({ name: '', nodes: { [node.id]: node }, connections: [] });
    const change = diffFlows(version(base), version({ ...kept, id: base.id }), nodeTypes).nodes[0];
    return change ? <NodeChanges node={change.node} properties={change.properties} /> : null;
  }
  if (isFlow(base) && isFlow(kept)) {
    return (
      <div className="-mx-4 max-h-72 overflow-y-auto">
        <FlowDiffView diff={diffFlows(base, kept, nodeTypes)} nodes={{ ...base.nodes, ...kept.nodes }} />
      </div>
    );
  }
  return null;
}

/** One thing both sides changed: the two values to choose from; texts can also be written anew. */
export function ConflictCard({ conflict, sides, resolution, onChange, disabled }: ConflictCardProps) {
  const { t } = useTranslation();
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const place = conflictPlace(conflict, nodeTypes);
  const schema = conflictSchema(conflict, nodeTypes);
  const values = { ours: conflictValue(conflict.ours, conflict, nodeTypes), theirs: conflictValue(conflict.theirs, conflict, nodeTypes) };
  const long = values.ours.includes('\n') || values.theirs.includes('\n');
  const lines = useMemo(() => (long ? diffLines(values.ours, values.theirs) : []), [long, values.ours, values.theirs]);
  const byPlace = conflictPlaces(conflict).length > 0;
  const custom = resolution?.use === 'custom' && !resolution.hunks;

  const edit = () => {
    const start = byPlace ? (resolution?.value ?? joinHunks(conflict, [])) : conflict[resolution?.use === 'theirs' ? 'theirs' : 'ours'];
    onChange({ use: 'custom', value: typeof start === 'string' ? start : '' });
  };

  const option = (side: SideKey) => {
    const chosen = resolution?.use === side;
    const kept = conflict.removed && conflict.removed !== side;
    return (
      <label
        className={`relative flex flex-col gap-1.5 min-w-0 p-3 rounded-md border-2 cursor-pointer focus-within:ring-2 focus-within:ring-accent ${
          chosen ? 'border-accent bg-accent-soft/50' : 'border-line hover:border-line-strong'
        } ${resolution && !chosen ? 'opacity-60 hover:opacity-100' : ''}`}
        data-testid={`conflict-${side}`}
      >
        <input type="radio" className="sr-only" name={conflict.key} checked={chosen} onChange={() => onChange({ use: side })} disabled={disabled} />
        <span className="flex items-center gap-1.5 text-2xs font-medium text-muted">
          <span className={`w-4 h-4 rounded-full border flex items-center justify-center shrink-0 ${chosen ? 'bg-accent border-accent text-accent-fg' : 'border-line-strong'}`}>
            {chosen && <Check className="w-3 h-3" aria-hidden="true" />}
          </span>
          <span className="truncate">{sides[side]}</span>
        </span>
        {conflict.removed ? (
          <>
            <span className={`text-sm font-medium ${kept ? 'text-fg' : 'text-danger-text'}`}>{t(kept ? 'project.keep' : 'project.remove')}</span>
            {kept && <KeptChanges base={conflict.base} kept={conflict[side]} />}
          </>
        ) : long ? (
          <Lines lines={lines} side={side} />
        ) : (
          <span className={`text-sm font-mono break-words ${values[side] ? 'text-fg' : 'text-faint italic'}`}>{values[side] || t('project.empty')}</span>
        )}
      </label>
    );
  };

  return (
    <section className="p-3 border border-line rounded-md bg-panel" data-testid="conflict" data-open={!resolution || undefined}>
      <h4 className="flex flex-wrap items-center gap-x-1 mb-2 text-xs text-muted">
        {place.map((part, index) => (
          <span key={index} className="flex items-center gap-1 min-w-0">
            {index > 0 && <ChevronRight className="w-3 h-3 shrink-0 text-faint" aria-hidden="true" />}
            <span className={index === place.length - 1 ? 'font-medium text-fg' : ''}>{part}</span>
          </span>
        ))}
      </h4>
      {byPlace ? (
        !custom && <HunkPicker conflict={conflict} sides={sides} picks={resolution?.hunks} onChange={onChange} disabled={disabled} label={place.join(', ')} />
      ) : (
        <div className="grid sm:grid-cols-2 gap-2" role="radiogroup" aria-label={place.join(', ')}>
          {option('ours')}
          {option('theirs')}
        </div>
      )}
      {conflict.text && !conflict.removed && (
        <div className="mt-2">
          {custom ? (
            <div className="p-3 rounded-md border-2 border-accent" data-testid="conflict-custom">
              <div className="flex items-center gap-1.5 mb-1.5 text-2xs font-medium text-muted">
                <span className="w-4 h-4 rounded-full bg-accent text-accent-fg flex items-center justify-center">
                  <Check className="w-3 h-3" aria-hidden="true" />
                </span>
                {t('project.own')}
              </div>
              <CodeEditor
                value={String(resolution.value ?? '')}
                onChange={(value) => onChange({ use: 'custom', value })}
                language={(schema?.language as CodeLanguage) || 'text'}
                aria-label={`${place.join(', ')}: ${t('project.own')}`}
              />
            </div>
          ) : (
            <button className="flex items-center gap-1 text-xs text-accent-text hover:underline disabled:opacity-40" onClick={edit} disabled={disabled}>
              <Pencil className="w-3 h-3" aria-hidden="true" />
              {t('project.edit')}
            </button>
          )}
        </div>
      )}
    </section>
  );
}
