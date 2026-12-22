import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { GitMerge, MoreHorizontal } from 'lucide-react';
import type { ProjectStatus, ProjectVersion } from '../../types/generated';
import { ContextMenu, type ContextMenuItem } from '../ContextMenu';
import { iconButton } from './styles';

export const CURRENT = 'current';

export interface VersionListProps {
  status: ProjectStatus | null;
  versions: ProjectVersion[] | null;
  more: boolean;
  onMore: () => void;
  selected: string;
  onSelect: (hash: string) => void;
  /** What can be done with a version. */
  menu: (version: ProjectVersion) => ContextMenuItem[];
  /** The branch whose history is shown. */
  branch: string;
  onBranch: (name: string) => void;
  /** The open flow, to show only its versions. */
  flowName?: string;
  onlyFlow: boolean;
  onOnlyFlow: (only: boolean) => void;
  disabled: boolean;
}

export const firstLine = (message: string) => message.split('\n')[0];

/** The current state and the saved versions, of the current branch or another one. */
export function VersionList(props: VersionListProps) {
  const { status, versions, more, onMore, selected, onSelect, menu, branch, onBranch, flowName, onlyFlow, onOnlyFlow, disabled } = props;
  const { t, i18n } = useTranslation();
  const [opened, setOpened] = useState<{ x: number; y: number; version: ProjectVersion } | null>(null);
  const date = new Intl.DateTimeFormat(i18n.language, { dateStyle: 'medium', timeStyle: 'short' });
  const rowClass = (active: boolean) => `border-b border-line ${active ? 'bg-accent-soft' : 'hover:bg-surface'}`;
  const own = !status || branch === status.branch;
  const branches = status?.branches ?? [];

  return (
    <div className="max-h-[40%] md:max-h-none md:w-72 shrink-0 border-b md:border-b-0 md:border-r border-line overflow-y-auto">
      {own && (
        <button
          className={`w-full flex items-center gap-2 text-left px-3 py-2.5 text-xs font-medium text-fg ${rowClass(selected === CURRENT)}`}
          onClick={() => onSelect(CURRENT)}
          aria-pressed={selected === CURRENT}
        >
          {t('versions.current')}
          {!!status?.changes && (
            <span className="text-warn-text" title={t('project.changes', { count: status.changes })}>
              ●{status.changes}
            </span>
          )}
        </button>
      )}
      {(branches.length > 1 || flowName) && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-1.5 border-b border-line bg-surface text-2xs text-muted">
          {branches.length > 1 && (
            <select
              className="max-w-full bg-transparent text-2xs text-muted hover:text-fg rounded focus:outline-none focus:ring-2 focus:ring-accent"
              value={branch}
              onChange={(event) => onBranch(event.target.value)}
              aria-label={t('project.historyLabel')}
              disabled={disabled}
            >
              {branches.map(({ name }) => (
                <option key={name} value={name}>
                  {t('project.history', { branch: name })}
                </option>
              ))}
            </select>
          )}
          {flowName && (
            <label className="flex items-center gap-1.5 min-w-0">
              <input type="checkbox" className="h-3 w-3 accent-accent shrink-0" checked={onlyFlow} onChange={(event) => onOnlyFlow(event.target.checked)} />
              <span className="truncate">{t('project.onlyFlow', { name: flowName })}</span>
            </label>
          )}
        </div>
      )}
      {versions?.map((version) => {
        const title = firstLine(version.message);
        const open = (x: number, y: number) => setOpened({ x, y, version });
        return (
          <div
            key={version.hash}
            className={`flex items-center gap-1 pr-1.5 ${rowClass(selected === version.hash)}`}
            onContextMenu={(event) => {
              event.preventDefault();
              if (!disabled) open(event.clientX, event.clientY);
            }}
          >
            <button className="flex-1 min-w-0 text-left pl-3 py-2" onClick={() => onSelect(version.hash)} aria-pressed={selected === version.hash} data-testid="version">
              <div className="flex items-center gap-1.5 text-xs text-fg">
                {version.merged && <GitMerge className="w-3 h-3 shrink-0 text-accent-text" aria-label={t('project.merged')} />}
                <span className="truncate">{title}</span>
              </div>
              <div className="text-2xs text-faint truncate">
                {date.format(new Date(version.time))} · {version.author}
              </div>
            </button>
            <button
              className={iconButton}
              onClick={(event) => {
                const box = event.currentTarget.getBoundingClientRect();
                open(box.left, box.bottom + 2);
              }}
              disabled={disabled}
              aria-haspopup="menu"
              aria-label={t('project.actions', { name: title })}
            >
              <MoreHorizontal className="w-4 h-4" aria-hidden="true" />
            </button>
          </div>
        );
      })}
      {versions?.length === 0 && <div className="px-3 py-2 text-xs text-faint">{t('versions.none')}</div>}
      {more && (
        <button className="w-full px-3 py-2 text-xs text-accent-text hover:underline" onClick={onMore}>
          {t('versions.more')}
        </button>
      )}
      {opened && <ContextMenu x={opened.x} y={opened.y} items={menu(opened.version)} onClose={() => setOpened(null)} />}
    </div>
  );
}
