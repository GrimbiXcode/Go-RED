import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Pencil, RefreshCw, Trash2 } from 'lucide-react';
import { formatValue, HOME_DASHBOARD, unitOf } from '../lib/points';
import { useEditorStore } from '../store/editorStore';
import { useFlowStore } from '../store/flowStore';
import { notify } from '../store/notificationStore';
import { usePointStore } from '../store/pointStore';
import { errorMessage } from '../utils/errors';
import type { NodeContainer, PointDefinition, PointNode, PointState, PointUsage } from '../types/generated';
import { inputClass } from './config/types';
import { PointSettings } from './PointSettings';
import { SideTray } from './SideTray';

/** How often the values are read again while the tab is open. */
export const POINTS_POLL_MS = 3000;

export interface PointsPanelProps {
  /** Opens a node of any flow or subflow in its edit tray. */
  onOpen: (container: NodeContainer, nodeId: string) => void;
}

/** The settings of one point, saved without a deploy. */
function PointTray({ point, onClose, onSaved }: { point: PointState; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation();
  const [edited, setEdited] = useState<PointDefinition | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const save = async () => {
    if (!edited) return onClose();
    setBusy(true);
    try {
      await usePointStore.getState().save(edited);
      onSaved();
      onClose();
    } catch (reason) {
      setError(t('point.saveFailed', { error: errorMessage(reason) }));
      setBusy(false);
    }
  };
  return (
    <SideTray title={point.name} subtitle={point.path} testId="point-tray" onClose={onClose} onDone={() => void save()} doneDisabled={busy} dirty={edited !== null}>
      <PointSettings path={point.path} flowId="" edited={edited} onEdit={setEdited} error={error} />
    </SideTray>
  );
}

/**
 * The Data points tab: every data point with its value, and which nodes and
 * dashboards use it. Values are read again every few seconds; the panel is
 * only mounted while its tab is open.
 */
export function PointsPanel({ onOpen }: PointsPanelProps) {
  const { t, i18n } = useTranslation();
  const [points, setPoints] = useState<PointState[] | null>(null);
  const [usage, setUsage] = useState<Map<string, PointUsage>>(new Map());
  const [error, setError] = useState<string | null>(null);
  const [filter, setFilter] = useState('');
  const [editing, setEditing] = useState<PointState | null>(null);
  // Which nodes use a point is the server's knowledge: ask again after every save.
  const savedVersion = useFlowStore((state) => state.savedVersion);
  const otherTray = useEditorStore((state) => !!state.configNodeId || !!state.configGroupId || state.showSubflowProperties);

  const load = useCallback(async () => {
    try {
      const store = usePointStore.getState();
      const [list, used] = await Promise.all([store.list(), store.usage()]);
      setPoints(list);
      setUsage(new Map(used.map((entry) => [entry.path, entry])));
      setError(null);
    } catch (reason) {
      setError(errorMessage(reason));
    }
  }, []);
  useEffect(() => void load(), [load, savedVersion]);

  useEffect(() => {
    let active = true;
    let busy = false;
    const timer = setInterval(() => {
      if (busy || document.visibilityState === 'hidden') return;
      busy = true;
      usePointStore
        .getState()
        .list()
        .then((list) => {
          if (!active) return;
          setPoints(list);
          setError(null);
        })
        .catch((reason) => active && setError(errorMessage(reason)))
        .finally(() => (busy = false));
    }, POINTS_POLL_MS);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, []);

  // Another tray takes the same place.
  useEffect(() => {
    if (otherTray) setEditing(null);
  }, [otherTray]);

  const groups = useMemo(() => {
    const words = filter.toLowerCase().split(/\s+/).filter(Boolean);
    const byPart = new Map<string, PointState[]>();
    for (const point of points ?? []) {
      const text = `${point.path} ${point.name}`.toLowerCase();
      if (!words.every((word) => text.includes(word))) continue;
      const slash = point.path.indexOf('/');
      const part = slash < 0 ? '' : point.path.slice(0, slash);
      byPart.set(part, [...(byPart.get(part) ?? []), point]);
    }
    return [...byPart].sort(([a], [b]) => a.localeCompare(b));
  }, [points, filter]);

  const dashboardName = (dashboard: { id: string; name: string }) => dashboard.name || (dashboard.id === HOME_DASHBOARD ? t('pointsPanel.home') : dashboard.id);
  const containerName = (node: PointNode) => (node.subflow ? t('search.inSubflow', { name: node.flowName }) : node.flowName);
  const nodeName = (node: PointNode) => node.nodeName || node.nodeType;

  const remove = async (point: PointState) => {
    const used = usage.get(point.path);
    const users = [...(used?.nodes ?? []).map((node) => `${containerName(node)}: ${nodeName(node)}`), ...(used?.dashboards ?? []).map(dashboardName)];
    const question = [t('pointsPanel.confirmDelete', { path: point.path }), users.length > 0 && t('pointsPanel.stillUsed', { users: users.join(', ') })].filter(Boolean).join('\n\n');
    if (!window.confirm(question)) return;
    try {
      await usePointStore.getState().remove(point.path);
    } catch (reason) {
      notify('error', t('pointsPanel.deleteFailed', { message: errorMessage(reason) }));
    }
    await load();
  };

  const row = (point: PointState) => {
    const used = usage.get(point.path);
    const users = used ? used.nodes.length + used.dashboards.length : 0;
    const value = formatValue(point, i18n.language, { on: t('point.on'), off: t('point.off'), image: t('point.kinds.image'), rows: (count) => t('point.rows', { count }) });
    const states = [!point.active && !point.listening && t('pointsPanel.noSource'), !point.defined && t('pointsPanel.noSettings')].filter(Boolean);
    return (
      <li key={point.path} className="px-3 py-1.5" data-testid="points-item">
        <div className="flex items-center gap-2">
          <div className="flex-1 min-w-0">
            <div className="text-xs text-fg truncate">{point.name}</div>
            <div className="text-2xs text-faint font-mono truncate" title={point.path}>
              {point.path}
            </div>
          </div>
          <div className="max-w-[40%] truncate text-xs text-fg tabular-nums" title={value ?? undefined} data-testid="points-value">
            {value === null ? <span className="text-faint">{t('point.noValue')}</span> : `${value} ${unitOf(point)}`.trim()}
          </div>
          <button className="p-1 rounded text-faint hover:text-fg" onClick={() => setEditing(point)} aria-label={t('pointsPanel.edit', { name: point.name })}>
            <Pencil className="w-3.5 h-3.5" aria-hidden="true" />
          </button>
          <button className="p-1 rounded text-faint hover:text-danger-text" onClick={() => void remove(point)} aria-label={t('pointsPanel.delete', { name: point.name })}>
            <Trash2 className="w-3.5 h-3.5" aria-hidden="true" />
          </button>
        </div>
        {states.length > 0 && <div className="text-2xs text-muted">{states.join(', ')}</div>}
        {used && users === 0 && <div className="text-2xs text-warn-text">{t('pointsPanel.unused')}</div>}
        {used && users > 0 && (
          <div className="flex flex-wrap gap-x-2 text-2xs">
            {used.nodes.map((node) => (
              <button
                key={`${node.subflow ? 's' : 'f'}/${node.flowId}/${node.nodeId}`}
                className="max-w-full truncate text-accent-text hover:underline"
                onClick={() => onOpen({ kind: node.subflow ? 'subflow' : 'flow', id: node.flowId, name: node.flowName }, node.nodeId)}
                aria-label={t('pointsPanel.openNode', { node: nodeName(node), flow: containerName(node) })}
              >
                {containerName(node)}: {nodeName(node)}
              </button>
            ))}
            {used.dashboards.map((dashboard) => (
              <a
                key={dashboard.id}
                className="max-w-full truncate text-accent-text hover:underline"
                href={`/d/${encodeURIComponent(dashboard.id)}`}
                target="_blank"
                rel="noopener noreferrer"
                aria-label={t('pointsPanel.openDashboard', { name: dashboardName(dashboard) })}
              >
                {dashboardName(dashboard)}
              </a>
            ))}
          </div>
        )}
      </li>
    );
  };

  return (
    <div data-testid="points-panel">
      <div className="flex items-center gap-2 px-3 py-2 bg-surface border-b border-line">
        <h4 className="flex-1 text-xs font-semibold text-fg">{t('pointsPanel.title')}</h4>
        <button className="p-1 rounded text-muted hover:bg-sunken hover:text-fg" onClick={() => void load()} aria-label={t('pointsPanel.refresh')} title={t('pointsPanel.refresh')}>
          <RefreshCw className="w-3.5 h-3.5" aria-hidden="true" />
        </button>
      </div>
      <div className="px-3 py-2 border-b border-line">
        <input type="search" className={inputClass} value={filter} onChange={(event) => setFilter(event.target.value)} placeholder={t('pointsPanel.filter')} aria-label={t('pointsPanel.filter')} />
      </div>
      {error && (
        <div className="px-3 py-2 text-xs text-danger-text" role="alert">
          {error}
        </div>
      )}
      {points && groups.length === 0 && <div className="px-3 py-2 text-xs text-faint">{t(points.length === 0 ? 'pointsPanel.none' : 'pointsPanel.noMatch')}</div>}
      {groups.map(([part, list]) => (
        <section key={part} className="border-b border-line py-1" aria-label={part || undefined}>
          {part && <div className="px-3 py-1 text-2xs uppercase tracking-wide text-faint truncate">{part}</div>}
          <ul>{list.map(row)}</ul>
        </section>
      ))}
      {editing && <PointTray key={editing.path} point={editing} onClose={() => setEditing(null)} onSaved={() => void load()} />}
    </div>
  );
}
