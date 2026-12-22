import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, ChevronDown, Cloud, GitBranch, GitMerge, Plus, Trash2 } from 'lucide-react';
import { useEscape } from '../../hooks/useEscape';
import type { ProjectBranch, ProjectStatus } from '../../types/generated';
import { inputClass } from '../config/types';
import { iconButton, plainButton } from './styles';

export interface BranchMenuProps {
  status: ProjectStatus;
  disabled: boolean;
  onSwitch: (name: string) => void;
  onCreate: (name: string) => void;
  onMerge: (branch: ProjectBranch) => void;
  onDelete: (name: string) => void;
}

/** The current branch; opens the list to switch, merge, delete and create. */
export function BranchMenu({ status, disabled, onSwitch, onCreate, onMerge, onDelete }: BranchMenuProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState('');
  const ref = useRef<HTMLDivElement>(null);
  useEscape(() => setOpen(false), open);
  useEffect(() => {
    if (!open) return;
    const onDown = (event: MouseEvent) => {
      if (!ref.current?.contains(event.target as Node)) setOpen(false);
    };
    document.addEventListener('mousedown', onDown);
    return () => document.removeEventListener('mousedown', onDown);
  }, [open]);

  const choose = (action: () => void) => {
    setOpen(false);
    action();
  };

  return (
    <div className="relative min-w-0" ref={ref}>
      <button
        className={`${plainButton} max-w-full`}
        onClick={() => setOpen(!open)}
        disabled={disabled}
        aria-expanded={open}
        aria-haspopup="dialog"
        aria-label={`${t('project.branch')}: ${status.branch}`}
        data-testid="project-branch"
      >
        <GitBranch className="w-3.5 h-3.5 shrink-0 text-muted" aria-hidden="true" />
        <span className="truncate">{status.branch}</span>
        <ChevronDown className="w-3.5 h-3.5 shrink-0 text-faint" aria-hidden="true" />
      </button>
      {open && (
        <div
          className="absolute left-0 top-9 z-30 w-[min(24rem,calc(100vw-2.5rem))] bg-panel border border-line rounded-md shadow-float animate-fade-in"
          role="dialog"
          aria-label={t('project.branch')}
          data-testid="project-branches"
        >
          <ul className="max-h-[50vh] overflow-y-auto py-1">
            {status.branches.map((branch) => {
              const current = branch.name === status.branch;
              return (
                <li key={branch.name} className="flex items-center gap-1 pr-2 hover:bg-surface" data-testid="project-branch-row">
                  <button
                    className="flex-1 min-w-0 flex items-center gap-2 pl-3 py-2 text-left text-xs text-fg"
                    onClick={() => choose(() => !current && onSwitch(branch.name))}
                    aria-current={current || undefined}
                    title={branch.remoteOnly ? t('project.remoteOnly') : undefined}
                  >
                    <span className="w-3.5 shrink-0">
                      {current ? (
                        <Check className="w-3.5 h-3.5 text-accent-text" aria-hidden="true" />
                      ) : (
                        branch.remoteOnly && <Cloud className="w-3.5 h-3.5 text-faint" aria-label={t('project.remoteOnly')} />
                      )}
                    </span>
                    <span className={`truncate ${current ? 'font-medium' : ''}`}>{branch.name}</span>
                  </button>
                  {!current && (
                    <button
                      className="flex items-center gap-1 px-2 py-1 rounded text-xs text-accent-text hover:bg-accent-soft shrink-0"
                      onClick={() => choose(() => onMerge(branch))}
                      title={t('project.mergeInto', { name: branch.name, branch: status.branch })}
                      aria-label={t('project.mergeInto', { name: branch.name, branch: status.branch })}
                    >
                      <GitMerge className="w-3.5 h-3.5" aria-hidden="true" />
                      {t('project.merge')}
                    </button>
                  )}
                  {!current && !branch.remoteOnly && (
                    <button
                      className={iconButton}
                      onClick={() => choose(() => onDelete(branch.name))}
                      title={t('project.deleteBranch', { name: branch.name })}
                      aria-label={t('project.deleteBranch', { name: branch.name })}
                    >
                      <Trash2 className="w-3.5 h-3.5" aria-hidden="true" />
                    </button>
                  )}
                </li>
              );
            })}
          </ul>
          <form
            className="flex gap-2 p-2 border-t border-line"
            onSubmit={(event) => {
              event.preventDefault();
              if (!name.trim()) return;
              choose(() => onCreate(name.trim()));
              setName('');
            }}
          >
            <input
              type="text"
              className={inputClass}
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder={t('project.newBranch')}
              aria-label={t('project.newBranch')}
              spellCheck={false}
              maxLength={200}
            />
            <button type="submit" className={plainButton} disabled={!name.trim()}>
              <Plus className="w-3.5 h-3.5" aria-hidden="true" />
              {t('project.create')}
            </button>
          </form>
        </div>
      )}
    </div>
  );
}
