import { useEffect, useMemo, useState } from 'react';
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
import { useEscape } from '../hooks/useEscape';

const button = 'px-3 py-1.5 rounded text-xs font-medium text-fg border border-line hover:bg-sunken disabled:opacity-50';

/**
 * Shown when the server refused a save because the flow changed elsewhere
 * (another tab or user, PUT answered 409), with what differs. Saving pauses
 * until the user loads the server's version or saves their own over it.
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

  const [failed, setFailed] = useState('');
  const flowId = flow?.id;

  useEffect(() => {
    setTheirs(null);
    setFailed('');
    if (!conflict || !flowId) return;
    let active = true;
    fetchFlow(flowId)
      .then((current) => active && setTheirs(current))
      .catch((error) => active && setFailed(errorMessage(error)));
    return () => {
      active = false;
    };
  }, [conflict, flowId]);
  // There is no way around a decision, also not for what is open underneath.
  useEscape(() => undefined, conflict);

  if (!conflict) return null;

  const resolve = async (choice: 'reload' | 'overwrite') => {
    setBusy(true);
    try {
      await resolveConflict(choice);
    } catch (error) {
      notify('error', t('conflict.failed', { message: errorMessage(error) }));
    } finally {
      setBusy(false);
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
        {failed && <p className="px-4 pb-4 text-xs text-danger-text">{failed}</p>}
        {diff && theirs && flow && (
          <div className="flex-1 min-h-0 overflow-y-auto border-t border-line">
            <div className="px-4 pt-3 text-xs text-muted">{t('conflict.compareHint')}</div>
            <FlowDiffView diff={diff} nodes={{ ...theirs.nodes, ...flow.nodes }} />
          </div>
        )}
        <div className="flex items-center justify-end gap-2 px-4 py-3 border-t border-line">
          <button className={button} onClick={() => void resolve('reload')} disabled={busy} data-testid="conflict-reload">
            {t('conflict.reload')}
          </button>
          <button className={button} onClick={() => void resolve('overwrite')} disabled={busy} data-testid="conflict-overwrite">
            {t('conflict.overwrite')}
          </button>
        </div>
      </div>
    </div>
  );
}
