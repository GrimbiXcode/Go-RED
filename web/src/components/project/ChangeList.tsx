import { useLayoutEffect, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { dashboardTitle, itemFile, POINTS_FILE, type Comparison } from '../../lib/versionDiff';
import { containerName } from '../../lib/configNodes';
import { HOME_DASHBOARD } from '../../lib/points';
import type { RestoreKind } from '../../store/projectStore';
import { KindBadge } from '../DiffChange';
import { FlowComparison, type CompareAs } from './FlowComparison';

export interface ChangeListProps {
  comparison: Comparison;
  /** A button per flow, subflow and dashboard (restore). */
  action?: (kind: RestoreKind, id: string, name: string) => ReactNode;
  /** The files left out of the next version; with it every entry has a checkbox. */
  skipped?: ReadonlySet<string>;
  onSkip?: (file: string, skip: boolean) => void;
  /** The file to open at once: what the list is about. */
  focus?: string | null;
}

/** Everything that differs between two versions; flows and subflows open to their details. */
export function ChangeList({ comparison, action, skipped, onSkip, focus }: ChangeListProps) {
  const { t } = useTranslation();
  const { items, dashboards, points } = comparison;
  const [open, setOpen] = useState<string | null>(null);
  const [as, setAs] = useState<CompareAs>('list');

  // Before anyone can click: a later effect would close what they just opened.
  useLayoutEffect(() => {
    const only = items.length === 1 ? items[0] : items.find((item) => itemFile(item.kind, item.id) === focus);
    setOpen(only ? itemFile(only.kind, only.id) : null);
  }, [items, focus]);

  const checkbox = (file: string, name: string) =>
    skipped && (
      <input
        type="checkbox"
        className="h-3.5 w-3.5 accent-accent shrink-0"
        checked={!skipped.has(file)}
        onChange={(event) => onSkip?.(file, !event.target.checked)}
        aria-label={t('project.include', { name })}
      />
    );
  const row = 'flex items-center gap-2 px-3 py-2';

  return (
    <ul>
      {items.map((item) => {
        const file = itemFile(item.kind, item.id);
        const Chevron = open === file ? ChevronDown : ChevronRight;
        const name = containerName(item);
        return (
          <li key={file} className="border-b border-line" data-testid="version-item">
            <div className={row}>
              {checkbox(file, name)}
              <button
                className="flex-1 min-w-0 flex items-center gap-1.5 text-left text-xs text-fg"
                onClick={() => setOpen(open === file ? null : file)}
                aria-expanded={open === file}
              >
                <Chevron className="w-3.5 h-3.5 shrink-0 text-faint" aria-hidden="true" />
                <span className="truncate">{name}</span>
                <KindBadge kind={item.change} />
              </button>
              {action?.(item.kind, item.id, item.name || name)}
            </div>
            {open === file && <FlowComparison item={item} as={as} onChange={setAs} />}
          </li>
        );
      })}
      {dashboards.map(({ id, name, change }) => {
        const file = itemFile('dashboard', id);
        const title = dashboardTitle(id, name);
        return (
          <li key={file} className={`border-b border-line ${row}`} data-testid="version-dashboard">
            {checkbox(file, title)}
            <div className="flex-1 min-w-0 flex items-center gap-1.5 text-xs text-fg">
              <span className="truncate pl-5">{title}</span>
              <KindBadge kind={change} />
            </div>
            {action?.('dashboard', id, name || (id === HOME_DASHBOARD ? t('pointsPanel.home') : id))}
          </li>
        );
      })}
      {points.length > 0 && (
        <li className={`border-b border-line ${row} items-start`} data-testid="version-points">
          {checkbox(POINTS_FILE, t('project.points'))}
          <details className="flex-1 min-w-0 text-xs text-fg">
            <summary className="cursor-pointer">{t('versions.points', { count: points.length })}</summary>
            <ul className="mt-1 pl-5 font-mono text-2xs text-muted">
              {points.map((path) => (
                <li key={path} className="break-all">
                  {path}
                </li>
              ))}
            </ul>
          </details>
        </li>
      )}
    </ul>
  );
}
