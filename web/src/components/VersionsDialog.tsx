import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, RotateCcw } from 'lucide-react';
import { fetchVersion } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { diffFlows, isEmptyDiff, type ChangeKind, type FlowDiff } from '../lib/flowDiff';
import { subflowToFlow } from '../lib/subflows';
import { useFlowStore } from '../store/flowStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { useProjectStore } from '../store/projectStore';
import { notify } from '../store/notificationStore';
import type { Flow } from '../types/flow';
import type { NodeMetadata } from '../types/node';
import type { ProjectContent } from '../types/generated';
import { inputClass } from './config/types';
import { Dialog } from './Dialog';
import { FlowDiffView } from './FlowDiffView';

const CURRENT = 'current';

export interface VersionItem {
  kind: 'flow' | 'subflow';
  id: string;
  name: string;
  change: ChangeKind;
  diff: FlowDiff;
  nodes: Flow['nodes'];
}

const EMPTY = (id: string, name: string): Flow => ({ id, name, nodes: {}, connections: [] }) as unknown as Flow;

/** The flows and subflows that differ between two versions. */
export function compareVersions(before: ProjectContent | null, after: ProjectContent, nodeTypes: NodeMetadata[]): VersionItem[] {
  const items: VersionItem[] = [];
  const compare = (kind: VersionItem['kind'], old: Flow[], now: Flow[]) => {
    const oldById = new Map(old.map((flow) => [flow.id, flow]));
    const nowById = new Map(now.map((flow) => [flow.id, flow]));
    for (const id of new Set([...nowById.keys(), ...oldById.keys()])) {
      const a = oldById.get(id);
      const b = nowById.get(id);
      const name = (b || a)!.name;
      const diff = diffFlows(a || EMPTY(id, name), b || EMPTY(id, name), nodeTypes);
      if (a && b && isEmptyDiff(diff)) continue;
      items.push({ kind, id, name, change: !a ? 'added' : !b ? 'removed' : 'changed', diff, nodes: { ...a?.nodes, ...b?.nodes } });
    }
  };
  compare('flow', (before?.flows || []) as Flow[], after.flows as Flow[]);
  compare('subflow', (before?.subflows || []).map(subflowToFlow), after.subflows.map(subflowToFlow));
  return items.sort((a, b) => a.name.localeCompare(b.name));
}

/**
 * Versions of all flows: save the current state, look at what a version
 * changed or how it differs from now, and bring back single flows.
 */
export function VersionsDialog({ onClose }: { onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const versions = useProjectStore((state) => state.versions);
  const more = useProjectStore((state) => state.more);
  const load = useProjectStore((state) => state.load);
  const loadMore = useProjectStore((state) => state.loadMore);
  const save = useProjectStore((state) => state.save);
  const restore = useProjectStore((state) => state.restore);
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const flushSave = useFlowStore((state) => state.flushSave);

  const [selected, setSelected] = useState(CURRENT);
  const [againstNow, setAgainstNow] = useState(false);
  const [open, setOpen] = useState<string | null>(null);
  const [message, setMessage] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sides, setSides] = useState<{ before: ProjectContent | null; after: ProjectContent } | null>(null);
  /** Bumped to compare again after a save or restore. */
  const [round, setRound] = useState(0);

  /** Pending edits are saved and the versions loaded. The store may still hold versions of an earlier visit. */
  const [loaded, setLoaded] = useState(false);
  useEffect(() => {
    flushSave()
      .then(load)
      .then(() => setLoaded(true))
      .catch((reason) => setError(errorMessage(reason)));
  }, [flushSave, load]);

  const version = versions?.find((v) => v.hash === selected);
  // What is compared: the current state with the newest version, or a
  // version with the one before it, or with the current state.
  const beforeId = selected === CURRENT ? versions?.[0]?.hash : againstNow ? selected : version?.parent;
  const afterId = selected !== CURRENT && againstNow ? CURRENT : selected;
  const ready = loaded && versions !== null;
  useEffect(() => {
    if (!ready) return;
    let active = true;
    setSides(null);
    setOpen(null);
    Promise.all([beforeId ? fetchVersion(beforeId) : null, fetchVersion(afterId)])
      .then(([before, after]) => {
        if (!active) return;
        setSides({ before, after });
        setError(null);
      })
      .catch((reason) => active && setError(errorMessage(reason)));
    return () => {
      active = false;
    };
  }, [ready, beforeId, afterId, round]);

  const items = useMemo(() => (sides ? compareVersions(sides.before, sides.after, nodeTypes) : null), [sides, nodeTypes]);

  const run = useCallback(async (action: () => Promise<void>, failed: string) => {
    setBusy(true);
    try {
      await action();
      setRound((n) => n + 1);
    } catch (reason) {
      notify('error', t(failed, { message: errorMessage(reason) }));
    } finally {
      setBusy(false);
    }
  }, [t]);

  const saveVersion = () =>
    run(async () => {
      await save(message.trim());
      setMessage('');
      notify('success', t('versions.saved'));
    }, 'versions.saveFailed');

  /** The version an item can be brought back from: the selected one, or the last one for what changed since. */
  const source = selected === CURRENT ? versions?.[0]?.hash : selected;
  const sourceContent = selected === CURRENT || againstNow ? sides?.before : sides?.after;
  const canRestore = (item: VersionItem) => !!sourceContent?.[item.kind === 'flow' ? 'flows' : 'subflows'].some((entry) => entry.id === item.id);
  const restoreItem = (item: VersionItem) => {
    if (!source || !window.confirm(t('versions.confirmRestore', { name: item.name }))) return;
    void run(async () => {
      await restore(source, item.kind, item.id);
      notify('success', t('versions.restored', { name: item.name }));
    }, 'versions.restoreFailed');
  };

  const date = new Intl.DateTimeFormat(i18n.language, { dateStyle: 'medium', timeStyle: 'short' });
  const rowClass = (active: boolean) => `w-full text-left px-3 py-2 border-b border-line ${active ? 'bg-accent-soft' : 'hover:bg-surface'}`;

  return (
    <Dialog title={t('versions.title')} onClose={onClose} testId="versions-dialog" wide>
      <div className="flex h-[65vh]">
        <div className="w-64 shrink-0 border-r border-line overflow-y-auto">
          <button className={rowClass(selected === CURRENT)} onClick={() => setSelected(CURRENT)} aria-pressed={selected === CURRENT}>
            <div className="text-xs font-medium text-fg">{t('versions.current')}</div>
          </button>
          {versions?.map((v) => (
            <button key={v.hash} className={rowClass(selected === v.hash)} onClick={() => setSelected(v.hash)} aria-pressed={selected === v.hash} data-testid="version">
              <div className="text-xs text-fg truncate">{v.message.split('\n')[0]}</div>
              <div className="text-2xs text-faint truncate">
                {date.format(new Date(v.time))} · {v.author} · <span className="font-mono">{v.hash.slice(0, 7)}</span>
              </div>
            </button>
          ))}
          {versions?.length === 0 && <div className="px-3 py-2 text-xs text-faint">{t('versions.none')}</div>}
          {more && (
            <button className="w-full px-3 py-2 text-xs text-accent-text hover:underline" onClick={() => loadMore().catch((reason) => setError(errorMessage(reason)))}>
              {t('versions.more')}
            </button>
          )}
        </div>
        <div className="flex-1 min-w-0 overflow-y-auto">
          {selected === CURRENT ? (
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
                placeholder={t('versions.message')}
                aria-label={t('versions.message')}
              />
              <button
                type="submit"
                className="px-3 py-1.5 shrink-0 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-40"
                disabled={busy || message.trim() === '' || !items || items.length === 0}
              >
                {t('versions.save')}
              </button>
            </form>
          ) : (
            <div className="p-3 border-b border-line">
              <div className="text-xs text-fg whitespace-pre-wrap break-words">{version?.message}</div>
              <label className="mt-2 flex items-center gap-1.5 text-xs text-muted">
                <input type="checkbox" className="h-3.5 w-3.5 accent-accent" checked={againstNow} onChange={(event) => setAgainstNow(event.target.checked)} />
                {t('versions.againstNow')}
              </label>
            </div>
          )}
          {error && <div className="px-3 py-2 text-xs text-danger-text">{error}</div>}
          {items?.length === 0 && !error && <div className="px-3 py-2 text-xs text-muted">{t(selected === CURRENT ? 'versions.unchanged' : 'diff.none')}</div>}
          <ul>
            {items?.map((item) => {
              const key = `${item.kind}:${item.id}`;
              const Chevron = open === key ? ChevronDown : ChevronRight;
              return (
                <li key={key} className="border-b border-line" data-testid="version-item">
                  <div className="flex items-center gap-2 px-3 py-2">
                    <button className="flex-1 min-w-0 flex items-center gap-1.5 text-left text-xs text-fg" onClick={() => setOpen(open === key ? null : key)} aria-expanded={open === key}>
                      <Chevron className="w-3.5 h-3.5 shrink-0 text-faint" aria-hidden="true" />
                      <span className="truncate">{item.kind === 'subflow' ? t('search.inSubflow', { name: item.name }) : item.name}</span>
                      <span className="text-2xs text-faint shrink-0">{t(`diff.kind.${item.change}`)}</span>
                    </button>
                    {canRestore(item) && (
                      <button className="flex items-center gap-1 text-xs text-accent-text hover:underline disabled:opacity-40" onClick={() => restoreItem(item)} disabled={busy}>
                        <RotateCcw className="w-3 h-3" aria-hidden="true" />
                        {t('versions.restore')}
                      </button>
                    )}
                  </div>
                  {open === key && <FlowDiffView diff={item.diff} nodes={item.nodes} />}
                </li>
              );
            })}
          </ul>
        </div>
      </div>
    </Dialog>
  );
}
