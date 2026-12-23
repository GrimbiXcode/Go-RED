import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { GitMerge } from 'lucide-react';
import { useEscape } from '../hooks/useEscape';
import { conflictPlaces, takeSide, type Resolutions } from '../lib/project';
import { useFlowStore, type SaveConflict } from '../store/flowStore';
import { notify } from '../store/notificationStore';
import type { ProjectConflict } from '../types/generated';
import { errorMessage } from '../utils/errors';
import { ConflictCard } from './project/ConflictCard';
import { plainButton, primaryButton } from './project/styles';

/**
 * Asks about what somebody else and this tab changed differently; everything
 * else was merged. Saving pauses until each of it is decided.
 */
export function ConflictDialog() {
  const conflict = useFlowStore((state) => state.conflict);
  return conflict && <Decide conflict={conflict} />;
}

function Decide({ conflict: { items } }: { conflict: SaveConflict }) {
  const { t } = useTranslation();
  const resolveConflict = useFlowStore((state) => state.resolveConflict);
  const [busy, setBusy] = useState(false);
  const [resolutions, setResolutions] = useState<Resolutions>({});
  const decidedOn = useRef<ProjectConflict[]>(items);

  // The other side can have changed again: what was decided about the same conflicts stays.
  useEffect(() => {
    const before = new Set(decidedOn.current.map((item) => JSON.stringify(item)));
    decidedOn.current = items;
    const still = new Set(items.filter((item) => before.has(JSON.stringify(item))).map(({ key }) => key));
    setResolutions((current) => Object.fromEntries(Object.entries(current).filter(([key]) => still.has(key))));
  }, [items]);
  // There is no way around a decision, also not for what is open underneath.
  useEscape(() => undefined);

  const sides = { ours: t('project.mine'), theirs: t('project.theirs') };
  const all = (use: 'ours' | 'theirs') => setResolutions(Object.fromEntries(items.map((item) => [item.key, takeSide(item, use)])));
  const open = items.some(({ key }) => !resolutions[key]);

  const save = async () => {
    setBusy(true);
    try {
      await resolveConflict(Object.fromEntries(Object.entries(resolutions).map(([key, { use, value }]) => [key, { use, value }])));
    } catch (error) {
      notify('error', t('conflict.failed', { message: errorMessage(error) }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 bg-black/40 flex items-center justify-center z-50 p-4" role="dialog" aria-modal="true" aria-label={t('conflict.title')}>
      <div className="bg-panel rounded-md shadow-float w-full max-w-2xl max-h-[85vh] flex flex-col" data-testid="conflict-dialog">
        <div className="flex items-center gap-2 px-4 py-3 border-b border-line">
          <GitMerge className="w-4 h-4 text-accent-text" aria-hidden="true" />
          <h3 className="font-semibold text-sm text-fg">{t('conflict.title')}</h3>
        </div>
        <div className="flex-1 min-h-0 overflow-y-auto flex flex-col gap-3 p-3 bg-surface">
          {items.map((item) => (
            <ConflictCard
              key={item.key}
              conflict={item}
              sides={sides}
              resolution={resolutions[item.key]}
              onChange={(resolution) => setResolutions((current) => ({ ...current, [item.key]: resolution }))}
              disabled={busy}
            />
          ))}
        </div>
        <div className="flex flex-wrap items-center justify-end gap-2 px-4 py-3 border-t border-line">
          {(items.length > 1 || items.some((item) => conflictPlaces(item).length > 1)) && (
            <>
              <button className={plainButton} onClick={() => all('ours')} disabled={busy} data-testid="conflict-all-mine">
                {t('project.allMine')}
              </button>
              <button className={plainButton} onClick={() => all('theirs')} disabled={busy} data-testid="conflict-all-theirs">
                {t('project.allTheirs')}
              </button>
            </>
          )}
          <button className={primaryButton} onClick={() => void save()} disabled={busy || open} data-testid="conflict-save">
            {t('conflict.save')}
          </button>
        </div>
      </div>
    </div>
  );
}
