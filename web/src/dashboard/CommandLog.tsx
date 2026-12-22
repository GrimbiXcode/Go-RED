import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { LoggedCommand, PointState } from '../types/generated';
import { fetchCommands } from './api';
import { formatAge } from './condition';
import { usePointTexts } from './texts';

/** How many commands are shown before somebody asks for all. */
const FEW = 5;

/** Who operated the point, the newest first. */
export function CommandLog({ point, dashboardId, now }: { point: PointState; dashboardId: string; now: number }) {
  const { t } = useTranslation();
  const { target, language } = usePointTexts();
  const [log, setLog] = useState<LoggedCommand[]>([]);
  const [all, setAll] = useState(false);
  const { command, path } = point;
  useEffect(() => {
    let active = true;
    fetchCommands(dashboardId, path)
      .then((list) => active && Array.isArray(list) && setLog(list))
      .catch(() => undefined); // The last command is known without the log.
    return () => {
      active = false;
    };
  }, [dashboardId, path, command?.id, command?.status]);

  // Without the log, or until it is there, the last command.
  const list = log.length > 0 ? log : command ? [command] : [];
  if (list.length === 0) return null;
  return (
    <>
      <dt>{t('dashboard.lastCommand')}</dt>
      <dd>
        <ul data-testid="command-log">
          {(all ? list : list.slice(0, FEW)).map((entry) => (
            <li key={`${entry.at} ${String(entry.value)}`}>
              {[target(point, entry.value), entry.user, formatAge(Math.max(0, now - Date.parse(entry.at)), language), t(`dashboard.commandStatus.${entry.status}`)].filter(Boolean).join(', ')}
            </li>
          ))}
        </ul>
        {!all && list.length > FEW && (
          <button type="button" className="db-more" onClick={() => setAll(true)}>
            {t('dashboard.showAll', { count: list.length })}
          </button>
        )}
      </dd>
    </>
  );
}
