import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { AlertTriangle, ArrowRight, GitMerge, Undo2 } from 'lucide-react';
import { useEscape } from '../../hooks/useEscape';
import { conflictPlaces, stoppedFlows, takeSide, type Resolutions } from '../../lib/project';
import { compareContent } from '../../lib/versionDiff';
import { useFlowStore } from '../../store/flowStore';
import { useNodeTypesStore } from '../../store/nodeTypesStore';
import type { ProjectConflict } from '../../types/generated';
import { ChangeList } from './ChangeList';
import { ConflictCard } from './ConflictCard';
import { StopWarning } from './StopWarning';
import { plainButton, primaryButton } from './styles';
import type { PendingOffer } from './useProjectActions';

/** What a merge, revert, pick or reset does: first the conflicts to decide, then everything that changes. */
export function MergeView({ offer, branch, busy }: { offer: PendingOffer; branch: string; busy: boolean }) {
  const { t } = useTranslation();
  const { request, result, settle, error } = offer;
  const { kind, name } = request;
  const { conflicts } = result;
  const flows = useFlowStore((state) => state.flows);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const body = useRef<HTMLDivElement>(null);
  const [resolutions, setResolutions] = useState<Resolutions>({});
  // Another round may have other conflicts; what was decided about the same ones stays.
  useEffect(() => {
    setResolutions(Object.fromEntries(conflicts.filter(({ key }) => offer.resolutions[key]).map(({ key }) => [key, offer.resolutions[key]])));
  }, [offer, conflicts]);

  const comparison = useMemo(() => compareContent(result.before, result.after, nodeTypes), [result, nodeTypes]);
  const stops = stoppedFlows(flows, result.after, conflicts, resolutions);
  const open = conflicts.filter(({ key }) => !resolutions[key]).length;
  const touched = Object.keys(resolutions).length > 0;
  // Decisions are not thrown away by a key.
  useEscape(() => !touched && !busy && settle(null));

  const remote = kind === 'merge' && !name;
  const sides =
    kind === 'merge'
      ? remote
        ? { ours: t('project.mine'), theirs: t('project.theirs') }
        : { ours: branch, theirs: name }
      : { ours: t('project.now'), theirs: kind === 'revert' ? t('project.before') : name };
  const all = (use: 'ours' | 'theirs') => setResolutions(Object.fromEntries(conflicts.map((conflict) => [conflict.key, takeSide(conflict, use)])));
  const verb = { merge: t('project.merge'), revert: t('project.revert'), pick: t('project.pickNow'), reset: t('project.resetNow') }[kind];
  const decide = (conflict: ProjectConflict) => (resolution: Resolutions[string]) => setResolutions((current) => ({ ...current, [conflict.key]: resolution }));

  const nextOpen = () => {
    const card = body.current?.querySelector('[data-testid="conflict"][data-open]');
    card?.scrollIntoView?.({ block: 'center', behavior: 'smooth' });
    card?.querySelector('input')?.focus({ preventScroll: true });
  };

  return (
    <div className="flex flex-col h-full" data-testid="project-merge">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-2 border-b border-line text-xs">
        <h4 className="flex items-center gap-1.5 min-w-0 font-medium text-fg">
          {kind === 'merge' ? (
            <>
              <GitMerge className="w-3.5 h-3.5 shrink-0 text-muted" aria-hidden="true" />
              <span className="truncate">{remote ? t('project.server') : name}</span>
              <ArrowRight className="w-3 h-3 shrink-0 text-faint" aria-hidden="true" />
              <span className="truncate">{branch}</span>
            </>
          ) : (
            <>
              <Undo2 className="w-3.5 h-3.5 shrink-0 text-muted" aria-hidden="true" />
              <span className="truncate">
                {verb}: {name}
              </span>
            </>
          )}
        </h4>
        {conflicts.length > 0 && (
          <div className="flex flex-wrap items-center gap-2 sm:ml-auto">
            {(conflicts.length > 1 || conflicts.some((conflict) => conflictPlaces(conflict).length > 1)) && (
              <>
                <button className={plainButton} onClick={() => all('ours')} disabled={busy}>
                  {remote ? t('project.allMine') : t('project.allOf', { name: sides.ours })}
                </button>
                <button className={plainButton} onClick={() => all('theirs')} disabled={busy}>
                  {remote ? t('project.allTheirs') : t('project.allOf', { name: sides.theirs })}
                </button>
              </>
            )}
          </div>
        )}
      </div>
      <div ref={body} className="flex-1 min-h-0 overflow-y-auto">
        {conflicts.length > 0 && (
          <div className="flex flex-col gap-3 p-3 bg-surface border-b border-line">
            {conflicts.map((conflict) => (
              <ConflictCard key={conflict.key} conflict={conflict} sides={sides} resolution={resolutions[conflict.key]} onChange={decide(conflict)} disabled={busy} />
            ))}
          </div>
        )}
        {!comparison.empty && conflicts.length > 0 && <div className="px-3 pt-3 pb-1 text-2xs uppercase tracking-wide text-faint">{t('project.allChanges')}</div>}
        <ChangeList comparison={comparison} />
        {comparison.empty && conflicts.length === 0 && <div className="px-4 py-3 text-xs text-muted">{t('diff.none')}</div>}
      </div>
      <div className="flex flex-wrap items-center justify-end gap-2 px-4 py-3 border-t border-line">
        <div className="mr-auto min-w-0 flex flex-col gap-1">
          {error && (
            <div className="text-xs text-danger-text" role="alert">
              {error}
            </div>
          )}
          <StopWarning names={stops} />
          {open > 0 && (
            <button className="flex items-center gap-1.5 text-xs text-warn-text hover:underline" onClick={nextOpen} data-testid="conflicts-open">
              <AlertTriangle className="w-3.5 h-3.5" aria-hidden="true" />
              {t('project.open', { count: open })}
            </button>
          )}
        </div>
        <div className="flex gap-2 ml-auto">
          <button className={plainButton} onClick={() => settle(null)} disabled={busy}>
            {t('common.cancel')}
          </button>
          <button className={primaryButton} onClick={() => settle(resolutions)} disabled={busy || open > 0} data-testid="project-merge-done">
            {verb}
          </button>
        </div>
      </div>
    </div>
  );
}
