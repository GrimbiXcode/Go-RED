import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { GitBranch } from 'lucide-react';
import { useEditorStore } from '../../store/editorStore';
import { useFlowStore } from '../../store/flowStore';
import { useProjectStore } from '../../store/projectStore';
import { useSubflowStore } from '../../store/subflowStore';

/** Long enough for a few saves in a row to ask only once. */
const REFRESH_DELAY_MS = 800;

/** Branch, unsaved changes and what is to be sent and fetched; opens the project dialog. Hidden on a server without versions. */
export function ProjectStatusButton() {
  const { t } = useTranslation();
  const status = useProjectStore((state) => state.status);
  const refresh = useProjectStore((state) => state.refresh);
  const open = useEditorStore((state) => state.setShowVersions);
  // What the status depends on: saves here, and lists the server sends after a change anywhere.
  const savedVersion = useFlowStore((state) => state.savedVersion);
  const flows = useFlowStore((state) => state.flows);
  const subflows = useSubflowStore((state) => state.subflows);

  useEffect(() => {
    const timer = setTimeout(() => void refresh(), REFRESH_DELAY_MS);
    return () => clearTimeout(timer);
  }, [refresh, savedVersion, flows, subflows]);

  useEffect(() => {
    void refresh();
    const onFocus = () => void refresh();
    window.addEventListener('focus', onFocus);
    return () => window.removeEventListener('focus', onFocus);
  }, [refresh]);

  if (!status?.branch) return null;
  const { changes, remote } = status;
  const title = [
    `${t('project.branch')}: ${status.branch}`,
    changes > 0 && t('project.changes', { count: changes }),
    remote && remote.ahead > 0 && t('project.ahead', { count: remote.ahead }),
    remote && remote.behind > 0 && t('project.behind', { count: remote.behind }),
  ]
    .filter(Boolean)
    .join(' · ');
  return (
    <button
      className="flex items-center gap-1.5 shrink-0 px-1.5 h-5 rounded hover:bg-panel hover:text-fg"
      onClick={() => open(true)}
      title={title}
      aria-label={title}
      data-testid="project-status"
    >
      <GitBranch className="w-3 h-3 shrink-0" aria-hidden="true" />
      <span className="truncate max-w-[12rem]">{status.branch}</span>
      {changes > 0 && <span className="text-warn-text">●{changes}</span>}
      {remote && remote.ahead > 0 && <span>↑{remote.ahead}</span>}
      {remote && remote.behind > 0 && <span className="text-accent-text">↓{remote.behind}</span>}
    </button>
  );
}
