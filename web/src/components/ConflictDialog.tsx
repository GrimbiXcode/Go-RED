import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { GitMerge } from 'lucide-react';
import { useFlowStore } from '../store/flowStore';
import { notify } from '../store/notificationStore';
import { errorMessage } from '../utils/errors';
import { fetchFlow } from '../utils/api';
import { diffFlows } from '../lib/flowDiff';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { Flow } from '../types/flow';
import { FlowDiffView } from './FlowDiffView';

/**
 * Shown when the server refused a save because the flow changed elsewhere
 * (another tab or user, PUT answered 409). Saving pauses until the user
 * reloads the server's version or saves their own over it.
 */
export function ConflictDialog() {
  const { t } = useTranslation();
  const conflict = useFlowStore((state) => state.conflict);
  const resolveConflict = useFlowStore((state) => state.resolveConflict);
  const [busy, setBusy] = useState(false);
  const flow = useFlowStore((state) => state.flow);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const [theirs, setTheirs] = useState<Flow | null>(null);
  const diff = useMemo(() => (theirs && flow && theirs.id === flow.id ? diffFlows(theirs, flow, nodeTypes) : null), [theirs, flow, nodeTypes]);

  if (!conflict) return null;

  const resolve = async (choice: 'reload' | 'overwrite') => {
    setBusy(true);
    try {
      await resolveConflict(choice);
      setTheirs(null);
    } catch (error) {
      notify('error', t('conflict.failed', { message: errorMessage(error) }));
    } finally {
      setBusy(false);
    }
  };

  const compare = async () => {
    if (!flow) return;
    try {
      setTheirs(await fetchFlow(flow.id));
    } catch (error) {
      notify('error', t('conflict.failed', { message: errorMessage(error) }));
    }
  };

  return (
    <div className="fixed inset-0 bg-black/40 flex items-center justify-center z-50 p-4" role="dialog" aria-modal="true" aria-label={t('conflict.title')}>
      <div className="bg-panel rounded-md shadow-float w-full max-w-lg max-h-[80vh] flex flex-col" data-testid="conflict-dialog">
        <div className="flex items-center gap-2 px-4 py-3 border-b border-line">
          <GitMerge className="w-4 h-4 text-accent-text" aria-hidden="true" />
          <h3 className="font-semibold text-sm text-fg">{t('conflict.title')}</h3>
        </div>
        <p className="p-4 text-sm text-muted">{t('conflict.text')}</p>
        {diff && theirs && flow && (
          <div className="flex-1 min-h-0 overflow-y-auto border-t border-line">
            <div className="px-4 pt-3 text-xs text-muted">{t('conflict.compareHint')}</div>
            <FlowDiffView diff={diff} nodes={{ ...theirs.nodes, ...flow.nodes }} />
          </div>
        )}
        <div className="flex items-center justify-end gap-2 px-4 py-3 border-t border-line">
          {!diff && (
            <button className="mr-auto text-xs text-accent-text hover:underline" onClick={() => void compare()} disabled={busy}>
              {t('conflict.compare')}
            </button>
          )}
          <button
            className="px-3 py-1.5 rounded text-xs font-medium text-fg border border-line hover:bg-sunken disabled:opacity-50"
            onClick={() => void resolve('reload')}
            disabled={busy}
            data-testid="conflict-reload"
          >
            {t('conflict.reload')}
          </button>
          <button
            className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50"
            onClick={() => void resolve('overwrite')}
            disabled={busy}
            data-testid="conflict-overwrite"
          >
            {t('conflict.overwrite')}
          </button>
        </div>
      </div>
    </div>
  );
}
