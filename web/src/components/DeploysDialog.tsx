import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { RotateCcw } from 'lucide-react';
import { ApiError, fetchDeployed, fetchDeployState, fetchDeploys } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { diffFlows, isEmptyDiff } from '../lib/flowDiff';
import { mayDeploy, mayDevelop, useAccessStore } from '../lib/access';
import type { VersionItem } from '../lib/versionDiff';
import type { Flow } from '../types/flow';
import type { FlowDeploy, FlowDeployState } from '../types/generated';
import { selectCanDeploy, useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { notify } from '../store/notificationStore';
import { FlowComparison, type CompareAs } from './project/FlowComparison';
import { firstLine } from './project/VersionList';
import { Dialog } from './Dialog';

export interface DeploysDialogProps {
  flow: Flow;
  onClose: () => void;
}

/** What each deploy of the open flow made run, and the way back to it. */
export function DeploysDialog({ flow, onClose }: DeploysDialogProps) {
  const { t, i18n } = useTranslation();
  const [deploys, setDeploys] = useState<FlowDeploy[] | null>(null);
  const [selected, setSelected] = useState<number | null>(null);
  const [state, setState] = useState<FlowDeployState | null>(null);
  /** What runs, or the draft if nothing does. */
  const [current, setCurrent] = useState<Flow | null>(null);
  const [restore, setRestore] = useState<string[]>([]);
  const [as, setAs] = useState<CompareAs>('list');
  const [message, setMessage] = useState('');
  const [busy, setBusy] = useState(false);
  const nodeTypes = useNodeTypesStore((s) => s.nodeTypes);
  const flushSave = useFlowStore((s) => s.flushSave);
  const rollback = useFlowStore((s) => s.rollback);
  const hasEdits = useFlowStore(selectCanDeploy) && flow.status === 'running';
  const deployer = useAccessStore((s) => mayDeploy(s, flow.id));
  const developer = useAccessStore((s) => mayDevelop(s, flow.id));
  const deployerOfAll = useAccessStore((s) => mayDeploy(s));
  const flowId = flow.id;

  const load = useCallback(async () => {
    await flushSave();
    const [list, running] = await Promise.all([
      fetchDeploys(flowId),
      fetchDeployed(flowId).catch((error) => {
        if (error instanceof ApiError && error.status === 409) return null; // nothing runs
        throw error;
      }),
    ]);
    setDeploys(list);
    setCurrent((running?.flow as Flow | undefined) ?? useFlowStore.getState().flow);
    // The one to go back to is most often the one before.
    const past = list.filter((entry) => entry.kind !== 'draft');
    const at = past.findIndex((entry) => entry.running);
    setSelected((past[at + 1] ?? past[at] ?? list[0])?.id ?? null);
  }, [flowId, flushSave]);

  useEffect(() => {
    load().catch((error) => setMessage(errorMessage(error)));
  }, [load]);

  useEffect(() => {
    let active = true;
    setState(null);
    if (selected === null) return;
    fetchDeployState(flowId, selected)
      .then((result) => {
        if (!active) return;
        setState(result);
        // What other flows use, too, stays as it is unless one asks for it.
        setRestore(result.dependencies.filter((d) => d.missing || d.usedBy.length === 0).map((d) => d.key));
      })
      .catch((error) => active && setMessage(errorMessage(error)));
    return () => {
      active = false;
    };
  }, [flowId, selected]);

  const entry = deploys?.find((d) => d.id === selected);
  const isDraft = entry?.kind === 'draft';
  const item = useMemo<VersionItem | null>(() => {
    const before = isDraft ? flow : current;
    if (!state || !before) return null;
    const after = state.flow as Flow;
    return { kind: 'flow', id: flowId, name: after.name, change: 'changed', before, after, diff: diffFlows(before, after, nodeTypes) };
  }, [state, current, flow, flowId, isDraft, nodeTypes]);

  const date = new Intl.DateTimeFormat(i18n.language, { dateStyle: 'medium', timeStyle: 'medium' });
  const time = (d: FlowDeploy) => date.format(new Date(d.time));
  const kindOf = (d: FlowDeploy) => {
    const from = d.from ? deploys?.find((other) => other.id === d.from) : undefined;
    if (d.kind === 'rollback' && from) return t('deploys.backTo', { time: time(from) });
    return t(`deploys.kind.${d.kind}`, { defaultValue: d.kind });
  };

  const goBack = async () => {
    if (!entry) return;
    setBusy(true);
    setMessage('');
    try {
      await rollback(entry.id, restore);
      notify('success', t(isDraft ? 'deploys.draftBack' : 'deploys.done', { time: time(entry) }));
      onClose();
    } catch (error) {
      setMessage(t('deploys.failed', { message: errorMessage(error) }));
      setBusy(false);
    }
  };

  return (
    <Dialog
      title={t('deploys.title', { name: flow.name })}
      onClose={onClose}
      size="full"
      testId="deploys-dialog"
      footer={
        entry &&
        (entry.kind === 'draft' ? developer : deployer) && (
          <>
            {hasEdits && <span className="mr-auto text-xs text-warn-text">{t('deploys.editsKept')}</span>}
            <button
              className="flex items-center gap-1.5 px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-40"
              disabled={busy || !state || (!!entry.running && !hasEdits)}
              onClick={() => void goBack()}
            >
              <RotateCcw className="w-3.5 h-3.5" aria-hidden="true" />
              {t(isDraft ? 'deploys.takeDraft' : entry.running ? 'deploys.dropEdits' : 'deploys.goBack')}
            </button>
          </>
        )
      }
    >
      <div className="flex flex-col md:flex-row h-full">
        <ul className="max-h-[40%] md:max-h-none md:w-72 shrink-0 border-b md:border-b-0 md:border-r border-line overflow-y-auto">
          {deploys?.map((d) => (
            <li key={d.id}>
              <button
                className={`w-full text-left px-3 py-2 border-b border-line ${d.id === selected ? 'bg-accent-soft' : 'hover:bg-surface'}`}
                onClick={() => setSelected(d.id)}
                aria-pressed={d.id === selected}
                data-testid="deploy-entry"
              >
                <div className="flex items-center gap-2 text-xs text-fg">
                  <span>{time(d)}</span>
                  {d.running && <span className="ml-auto text-2xs font-medium text-ok-text">{t('deploys.running')}</span>}
                </div>
                <div className="text-2xs text-faint truncate">{[kindOf(d), d.by].filter(Boolean).join(' · ')}</div>
                {d.version && <div className="text-2xs text-muted truncate">{t('deploys.version', { name: firstLine(d.version.message) })}</div>}
              </button>
            </li>
          ))}
          {deploys?.length === 0 && <li className="px-3 py-2 text-xs text-faint">{t('deploys.none')}</li>}
        </ul>
        <div className="flex-1 min-h-0 min-w-0 overflow-y-auto">
          {message && (
            <div className="px-4 py-3 text-sm text-danger" role="alert">
              {message}
            </div>
          )}
          {state && state.dependencies.length > 0 && (
            <fieldset className="px-4 py-3 border-b border-line text-xs text-fg space-y-1.5">
              <legend className="float-left w-full mb-1.5 font-medium">{t('deploys.dependencies')}</legend>
              {state.dependencies.map((d) => (
                <label key={d.key} className="flex items-baseline gap-2 clear-both">
                  <input
                    type="checkbox"
                    className="accent-accent"
                    checked={restore.includes(d.key)}
                    disabled={d.missing || !deployerOfAll}
                    onChange={(event) => setRestore((keys) => (event.target.checked ? [...keys, d.key] : keys.filter((key) => key !== d.key)))}
                  />
                  <span>
                    {t(`deploys.dependency.${d.kind}`, { name: d.name || d.id })}
                    <span className="text-muted">
                      {d.missing && ` · ${t('deploys.missing')}`}
                      {d.usedBy.length > 0 && ` · ${t('deploys.usedBy', { names: d.usedBy.join(', ') })}`}
                    </span>
                  </span>
                </label>
              ))}
            </fieldset>
          )}
          {item &&
            (isEmptyDiff(item.diff) ? (
              <div className="px-4 py-3 text-sm text-muted">{t(isDraft ? 'deploys.sameDraft' : 'deploys.same')}</div>
            ) : (
              <>
                <div className="px-4 py-3 text-xs text-muted">{t(isDraft ? 'deploys.compareDraft' : current?.status === 'running' ? 'deploys.compare' : 'deploys.compareStopped')}</div>
                <FlowComparison item={item} as={as} onChange={setAs} />
              </>
            ))}
        </div>
      </div>
    </Dialog>
  );
}
