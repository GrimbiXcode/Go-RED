import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { fetchSchedule } from '../utils/api';
import type { ScheduleResponse } from '../types/generated';

const KEYS = ['repeat', 'at', 'days', 'crontab', 'betweenEvery', 'betweenStart', 'betweenEnd'];
const SCHEDULED = ['time', 'between', 'cron'];

export interface SchedulePreviewProps {
  config: Record<string, unknown>;
  /** Reports a schedule the server refuses; null withdraws it. Must be stable. */
  setInvalid: (key: string, message: string | null) => void;
}

/** The next times an inject node with this configuration fires, worked out by the server in its time zone. */
export function SchedulePreview({ config, setInvalid }: SchedulePreviewProps) {
  const { t, i18n } = useTranslation();
  const [schedule, setSchedule] = useState<ScheduleResponse | null>(null);
  const scheduled = SCHEDULED.includes(String(config.repeat));
  const query = JSON.stringify(Object.fromEntries(KEYS.filter((key) => config[key] !== undefined && config[key] !== null).map((key) => [key, String(config[key])])));

  useEffect(() => {
    if (!scheduled) {
      setSchedule(null);
      setInvalid('schedule', null);
      return;
    }
    let active = true;
    const timer = setTimeout(() => {
      fetchSchedule(JSON.parse(query))
        .then((result) => {
          if (!active) return;
          setSchedule(result);
          setInvalid('schedule', result.error || null);
        })
        .catch(() => {
          // Without an answer there is no preview; the deploy still checks the schedule.
          if (!active) return;
          setSchedule(null);
          setInvalid('schedule', null);
        });
    }, 250);
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [scheduled, query, setInvalid]);

  if (!scheduled || !schedule) return null;
  if (schedule.error) {
    return (
      <div className="mt-4 text-xs text-danger-text bg-danger-soft rounded p-2" data-testid="schedule-error">
        {schedule.error}
      </div>
    );
  }
  // Times are the server's: shown as written there, not in the browser's zone.
  const format = new Intl.DateTimeFormat(i18n.language, { weekday: 'short', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', timeZone: 'UTC' });
  return (
    <div className="mt-4 bg-surface rounded p-2" data-testid="schedule-preview">
      <div className="text-xs font-medium text-muted">{t('schedule.next', { zone: schedule.zone })}</div>
      {schedule.next.length === 0 ? (
        <div className="mt-1 text-xs text-warn-text">{t('schedule.never')}</div>
      ) : (
        <ol className="mt-1 space-y-0.5 text-xs text-fg tabular-nums">
          {schedule.next.map((time) => (
            <li key={time}>
              <time dateTime={time}>{format.format(new Date(`${time.slice(0, 19)}Z`))}</time>
            </li>
          ))}
        </ol>
      )}
      {config.repeat !== 'cron' && <div className="mt-1 text-2xs text-faint font-mono">{schedule.cron}</div>}
    </div>
  );
}
