import { lazy, Suspense, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { List, Workflow } from 'lucide-react';
import type { VersionItem } from '../../lib/versionDiff';
import { FlowDiffView } from '../FlowDiffView';

const FlowDiffCanvas = lazy(() => import('../FlowDiffCanvas').then((module) => ({ default: module.FlowDiffCanvas })));

export type CompareAs = 'list' | 'canvas';

export interface FlowComparisonProps {
  item: VersionItem;
  as: CompareAs;
  onChange: (as: CompareAs) => void;
}

/** What differs in one flow, as a list or drawn on the canvas. */
export function FlowComparison({ item, as, onChange }: FlowComparisonProps) {
  const { t } = useTranslation();
  const { before, after, diff } = item;
  const nodes = useMemo(() => ({ ...before.nodes, ...after.nodes }), [before, after]);
  const tab = (value: CompareAs, Icon: typeof List) => (
    <button
      className={`flex items-center gap-1 px-2 py-1 rounded text-2xs ${as === value ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg'}`}
      onClick={() => onChange(value)}
      aria-pressed={as === value}
    >
      <Icon className="w-3 h-3" aria-hidden="true" />
      {t(`project.${value}`)}
    </button>
  );
  return (
    <div className="border-t border-line bg-app/40" data-testid="project-comparison">
      <div className="flex justify-end px-3 pt-2">
        <div className="flex rounded bg-sunken p-0.5" role="group" aria-label={t('project.view')}>
          {tab('list', List)}
          {tab('canvas', Workflow)}
        </div>
      </div>
      {as === 'list' ? (
        <FlowDiffView diff={diff} nodes={nodes} />
      ) : (
        <div className="h-[45vh] md:h-[60vh] mt-2">
          <Suspense fallback={null}>
            <FlowDiffCanvas before={before} after={after} diff={diff} />
          </Suspense>
        </div>
      )}
    </div>
  );
}
