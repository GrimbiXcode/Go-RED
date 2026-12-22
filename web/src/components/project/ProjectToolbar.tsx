import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { MoreHorizontal, RefreshCw } from 'lucide-react';
import type { ProjectStatus } from '../../types/generated';
import { useProjectStore } from '../../store/projectStore';
import { ContextMenu } from '../ContextMenu';
import { BranchMenu } from './BranchMenu';
import { RemoteForm } from './RemoteForm';
import { iconButton, plainButton, primaryButton } from './styles';
import type { ProjectActions } from './useProjectActions';

/** The top row: the branch, and the one button that keeps the project in step with the Git server. */
export function ProjectToolbar({ status, actions, onSync }: { status: ProjectStatus; actions: ProjectActions; onSync: () => void }) {
  const { t } = useTranslation();
  const disconnect = useProjectStore((state) => state.disconnect);
  const [form, setForm] = useState(false);
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null);
  const { remote, branch } = status;
  const busy = actions.busy || actions.offer !== null;

  return (
    <div className="flex items-center justify-between gap-2 px-3 py-2 border-b border-line">
      <BranchMenu
        status={status}
        disabled={busy}
        onSwitch={(name) => void actions.switchBranch(name)}
        onCreate={(name) => void actions.createBranch(name)}
        onDelete={(name) => void actions.deleteBranch(name)}
        onMerge={({ name, head }) =>
          void actions.merge(t('project.mergeInto', { name, branch }), { kind: 'merge', version: head, name, message: t('project.message.merge', { name }) })
        }
      />
      {remote ? (
        <div className="flex items-center gap-1 shrink-0">
          <button className={primaryButton} onClick={onSync} disabled={busy} title={remote.url} data-testid="project-sync">
            <RefreshCw className={`w-3.5 h-3.5 ${actions.busy ? 'animate-spin' : ''}`} aria-hidden="true" />
            {t('project.sync')}
            {remote.ahead > 0 && <span aria-label={t('project.ahead', { count: remote.ahead })}>↑{remote.ahead}</span>}
            {remote.behind > 0 && <span aria-label={t('project.behind', { count: remote.behind })}>↓{remote.behind}</span>}
          </button>
          <button
            className={iconButton}
            onClick={(event) => {
              const box = event.currentTarget.getBoundingClientRect();
              setMenu({ x: box.right - 224, y: box.bottom + 4 });
            }}
            disabled={busy}
            aria-haspopup="menu"
            aria-label={t('project.server')}
            title={t('project.server')}
          >
            <MoreHorizontal className="w-4 h-4" aria-hidden="true" />
          </button>
        </div>
      ) : (
        <button className={plainButton} onClick={() => setForm(true)} disabled={busy}>
          {t('project.connect')}
        </button>
      )}
      {menu && remote && (
        <ContextMenu
          {...menu}
          onClose={() => setMenu(null)}
          items={[
            { id: 'change', label: t('project.change'), onSelect: () => setForm(true) },
            {
              id: 'disconnect',
              label: t('project.disconnect'),
              danger: true,
              onSelect: () => {
                if (window.confirm(t('project.confirmDisconnect', { url: remote.url }))) void actions.run(disconnect);
              },
            },
          ]}
        />
      )}
      {form && <RemoteForm remote={remote} onClose={() => setForm(false)} />}
    </div>
  );
}
