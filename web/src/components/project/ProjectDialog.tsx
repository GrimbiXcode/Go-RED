import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { RotateCcw } from 'lucide-react';
import { ApiError, fetchFlow, fetchSubflow, fetchVersion } from '../../utils/api';
import { projectError } from '../../lib/project';
import { changedNames, compareContent, itemFile, POINTS_FILE } from '../../lib/versionDiff';
import { useFlowStore } from '../../store/flowStore';
import { useNodeTypesStore } from '../../store/nodeTypesStore';
import { notify } from '../../store/notificationStore';
import { useProjectStore, type RestoreKind } from '../../store/projectStore';
import type { ProjectContent, ProjectVersion } from '../../types/generated';
import type { ContextMenuItem } from '../ContextMenu';
import { inputClass } from '../config/types';
import { SECRET_PLACEHOLDER } from '../config/widgets';
import { Dialog } from '../Dialog';
import { BranchHere } from './BranchHere';
import { ChangeList } from './ChangeList';
import { LeavePrompt } from './LeavePrompt';
import { MergeView } from './MergeView';
import { ProjectToolbar } from './ProjectToolbar';
import { primaryButton } from './styles';
import { useProjectActions } from './useProjectActions';
import { CURRENT, firstLine, VersionList } from './VersionList';

/**
 * Whether a restore drops secrets: versions hold none, and only nodes that
 * exist in both keep theirs.
 */
async function losesSecrets(kind: 'flow' | 'subflow', id: string, nodes: Record<string, { type: string }>): Promise<boolean> {
  try {
    const now = await (kind === 'flow' ? fetchFlow(id) : fetchSubflow(id));
    return Object.values(now.nodes).some((node) => nodes[node.id]?.type !== node.type && Object.values(node.config ?? {}).includes(SECRET_PLACEHOLDER));
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return false; // deleted: there is nothing to lose
    throw error;
  }
}

const NOTHING: ReadonlySet<string> = new Set();

/**
 * The project: its branch and Git server on top, below the current state
 * and the saved versions with what changed in them. A merge (or a revert,
 * pick, reset) takes the place of the versions until it is done or called
 * off. Restoring saves the current state as a version first, so nothing
 * that is in a version gets lost by it.
 */
export function ProjectDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const status = useProjectStore((state) => state.status);
  const versions = useProjectStore((state) => state.versions);
  const more = useProjectStore((state) => state.more);
  const filter = useProjectStore((state) => state.filter);
  const load = useProjectStore((state) => state.load);
  const loadMore = useProjectStore((state) => state.loadMore);
  const setFilter = useProjectStore((state) => state.setFilter);
  const save = useProjectStore((state) => state.save);
  const restore = useProjectStore((state) => state.restore);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const flushSave = useFlowStore((state) => state.flushSave);
  const openName = useFlowStore((state) => state.flow?.name);
  const openFile = useFlowStore((state) => (state.flow ? itemFile(state.subflow ? 'subflow' : 'flow', state.flow.id) : null));
  const loads = useProjectStore((state) => state.loads);
  const actions = useProjectActions();

  const [selected, setSelected] = useState(CURRENT);
  const [againstNow, setAgainstNow] = useState(false);
  const [message, setMessage] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [sides, setSides] = useState<{ before: ProjectContent | null; after: ProjectContent } | null>(null);
  const [skipped, setSkipped] = useState(NOTHING);
  const [branchFrom, setBranchFrom] = useState<ProjectVersion | null>(null);
  const fail = useCallback((reason: unknown) => setError(projectError(reason)), []);

  /** Pending edits are saved and the versions loaded. The store may still hold versions of an earlier visit. */
  const [loaded, setLoaded] = useState(false);
  useEffect(() => {
    useProjectStore.setState({ filter: { branch: null, file: null } });
    flushSave()
      .then(load)
      .then(() => {
        setLoaded(true);
        // What the Git server has is news, not a condition: without an answer the last one stays.
        const { status: now, fetchRemote } = useProjectStore.getState();
        if (now?.remote) void fetchRemote().catch(() => undefined);
      })
      .catch(fail);
  }, [flushSave, load, fail]);

  const branch = filter.branch ?? status?.branch ?? '';
  const ownHistory = !filter.branch || filter.branch === status?.branch;
  const version = versions?.find((v) => v.hash === selected);
  // An operation can change the list: what was selected may be gone.
  useEffect(() => {
    if (!versions) return;
    setSelected((now) => (versions.some((v) => v.hash === now) || (now === CURRENT && ownHistory) ? now : ownHistory ? CURRENT : (versions[0]?.hash ?? '')));
  }, [versions, ownHistory]);

  // What is compared: the current state with the newest version, or a
  // version with the one before it, or with the current state.
  const head = status ? status.head : filter.file || !ownHistory ? '' : versions?.[0]?.hash;
  const beforeId = selected === CURRENT ? head : againstNow ? selected : version?.parent;
  const afterId = selected !== CURRENT && againstNow ? CURRENT : selected;
  const ready = loaded && versions !== null && (selected === CURRENT || !!version);
  useEffect(() => {
    if (!ready) return;
    let active = true;
    setSides(null);
    Promise.all([beforeId ? fetchVersion(beforeId) : null, fetchVersion(afterId)])
      .then(([before, after]) => {
        if (!active) return;
        setSides({ before, after });
        setError(null);
      })
      .catch((reason) => active && fail(reason));
    return () => {
      active = false;
    };
  }, [ready, beforeId, afterId, loads, fail]);

  const comparison = useMemo(() => (sides ? compareContent(sides.before, sides.after, nodeTypes) : null), [sides, nodeTypes]);
  const changed = comparison ? changedNames(comparison, skipped) : '';
  const files = comparison
    ? [
        ...comparison.items.map((item) => itemFile(item.kind, item.id)),
        ...comparison.dashboards.map((d) => itemFile('dashboard', d.id)),
        ...(comparison.points.length > 0 ? [POINTS_FILE] : []),
      ]
    : [];
  const chosen = files.filter((file) => !skipped.has(file));
  const some = chosen.length < files.length;
  const unchanged = !!comparison?.empty && !status?.changes;

  useEffect(() => setSkipped(NOTHING), [status?.head]);

  const saveVersion = () =>
    actions.run(async () => {
      await save(message.trim() || changed || t('versions.current'), some ? chosen : undefined);
      setMessage('');
      notify('success', t('versions.saved'));
    });

  const sync = async () => {
    await actions.sync(message.trim());
    if (!useProjectStore.getState().status?.changes) setMessage('');
  };

  /** The version an item can be brought back from: the selected one, or the last one for what changed since. */
  const source = selected === CURRENT ? head : selected;
  const sourceContent = selected === CURRENT || againstNow ? sides?.before : sides?.after;
  const restoreItem = (kind: RestoreKind, id: string, name: string) => {
    if (!source || (kind === 'dashboard' && !window.confirm(t('versions.confirmRestoreDashboard', { name })))) return;
    void actions.run(async () => {
      const nodes = kind === 'dashboard' ? undefined : sourceContent?.[`${kind}s`].find((entry) => entry.id === id)?.nodes;
      if (kind !== 'dashboard' && nodes && (await losesSecrets(kind, id, nodes)) && !window.confirm(t('versions.confirmSecrets', { name }))) return;
      await restore(source, kind, id, t('versions.beforeRestore', { name }));
      notify('success', t('versions.restored', { name }));
    });
  };
  const restoreButton = (kind: RestoreKind, id: string, name: string) =>
    !!sourceContent?.[`${kind}s`]?.some((entry) => entry.id === id) && (
      <button className="flex items-center gap-1 text-xs text-accent-text hover:underline disabled:opacity-40" onClick={() => restoreItem(kind, id, name)} disabled={actions.busy}>
        <RotateCcw className="w-3 h-3" aria-hidden="true" />
        {t('versions.restore')}
      </button>
    );

  const versionMenu = (entry: ProjectVersion): ContextMenuItem[] => {
    const name = firstLine(entry.message);
    const merge = (kind: 'revert' | 'pick' | 'reset', label: string, text: string) => () => void actions.merge(label, { kind, version: entry.hash, name, message: text });
    const items: ContextMenuItem[] = [
      {
        id: 'compare',
        label: t('versions.againstNow'),
        onSelect: () => {
          setSelected(entry.hash);
          setAgainstNow(true);
        },
      },
    ];
    if (!status) return items;
    if (ownHistory) items.push({ id: 'revert', label: t('project.revert'), onSelect: merge('revert', t('project.revert'), t('project.message.revert', { name })) });
    else items.push({ id: 'pick', label: t('project.pick', { branch: status.branch }), onSelect: merge('pick', t('project.pick', { branch: status.branch }), entry.message) });
    items.push({ id: 'branch', label: t('project.branchHere'), onSelect: () => setBranchFrom(entry) });
    if (entry.hash !== status.head || status.changes > 0) {
      items.push(
        { id: 'sep', label: '', separator: true },
        { id: 'reset', label: t('project.reset'), onSelect: merge('reset', t('project.reset'), t('project.message.reset', { name })) }
      );
    }
    return items;
  };

  return (
    <>
      <Dialog title={t('versions.title')} onClose={onClose} testId="project-dialog" size="full" dirty={message.trim() !== '' || actions.offer !== null}>
        <div className="flex flex-col h-full">
          {status && <ProjectToolbar status={status} actions={actions} onSync={() => void sync()} />}
          <div className="flex-1 min-h-0">
            {actions.offer && status ? (
              <MergeView offer={actions.offer} branch={status.branch} busy={actions.busy} />
            ) : (
              <div className="flex flex-col md:flex-row h-full">
                <VersionList
                  status={status}
                  versions={versions}
                  more={more}
                  onMore={() => loadMore().catch(fail)}
                  selected={selected}
                  onSelect={(hash) => {
                    setSelected(hash);
                    setAgainstNow(false);
                  }}
                  menu={versionMenu}
                  branch={branch}
                  onBranch={(name) => void setFilter({ branch: name === status?.branch ? null : name }).catch(fail)}
                  flowName={openName}
                  onlyFlow={!!filter.file}
                  onOnlyFlow={(only) => void setFilter({ file: only ? openFile : null }).catch(fail)}
                  disabled={actions.busy}
                />
                <div className="flex-1 min-h-0 min-w-0 overflow-y-auto">
                  {selected === CURRENT
                    ? comparison &&
                      !unchanged && (
                        <form
                          className="flex gap-2 p-3 border-b border-line"
                          onSubmit={(event) => {
                            event.preventDefault();
                            void saveVersion();
                          }}
                        >
                          <input
                            type="text"
                            className={inputClass}
                            value={message}
                            maxLength={500}
                            onChange={(event) => setMessage(event.target.value)}
                            placeholder={changed || t('versions.message')}
                            aria-label={t('versions.message')}
                          />
                          <button type="submit" className={primaryButton} disabled={actions.busy || !comparison || (some && chosen.length === 0)}>
                            {t('versions.save')}
                          </button>
                        </form>
                      )
                    : version && (
                        <div className="p-3 border-b border-line">
                          <div className="text-xs text-fg whitespace-pre-wrap break-words">{version.message}</div>
                          <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
                            <label className="flex items-center gap-1.5">
                              <input type="checkbox" className="h-3.5 w-3.5 accent-accent" checked={againstNow} onChange={(event) => setAgainstNow(event.target.checked)} />
                              {t('versions.againstNow')}
                            </label>
                            <span className="font-mono text-2xs text-faint">{version.hash.slice(0, 7)}</span>
                          </div>
                        </div>
                      )}
                  {error && <div className="px-3 py-2 text-xs text-danger-text">{error}</div>}
                  {comparison?.empty && !error && (selected !== CURRENT || unchanged) && (
                    <div className="px-3 py-2 text-xs text-muted">{t(selected === CURRENT ? 'versions.unchanged' : 'diff.none')}</div>
                  )}
                  {comparison && (
                    <ChangeList
                      comparison={comparison}
                      action={restoreButton}
                      skipped={selected === CURRENT && files.length > 1 ? skipped : undefined}
                      onSkip={(file, skip) => setSkipped(new Set(skip ? [...skipped, file] : [...skipped].filter((entry) => entry !== file)))}
                      focus={filter.file}
                    />
                  )}
                </div>
              </div>
            )}
          </div>
        </div>
      </Dialog>
      {actions.question && <LeavePrompt question={actions.question} onCancel={actions.dismissQuestion} />}
      {branchFrom && (
        <BranchHere
          from={firstLine(branchFrom.message)}
          onClose={() => setBranchFrom(null)}
          onCreate={(name) => {
            setBranchFrom(null);
            void actions.createBranch(name, branchFrom.hash);
          }}
        />
      )}
    </>
  );
}
