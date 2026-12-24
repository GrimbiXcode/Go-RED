import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Info, MessageCircleQuestion, OctagonAlert, TriangleAlert, X } from 'lucide-react';
import type { AnswerRequest, Notice } from '../types/generated';
import { formatAge } from './condition';
import { FormFields } from './FormFields';
import { answerQuestion, useLiveStore, type Refusal } from './live';

const ICONS = { info: Info, warning: TriangleAlert, alarm: OctagonAlert };

/** "4 min", until a question runs out. */
function remaining(ms: number, language: string): string {
  const seconds = Math.max(0, Math.ceil(ms / 1000));
  const [value, unit] = seconds < 60 ? [seconds, 'second'] : seconds < 3600 ? [Math.ceil(seconds / 60), 'minute'] : [Math.ceil(seconds / 3600), 'hour'];
  return new Intl.NumberFormat(language, { style: 'unit', unit, unitDisplay: 'short' }).format(value);
}

function QuestionCard({ notice, now, online }: { notice: Notice; now: number; online: boolean }) {
  const { t, i18n } = useTranslation();
  const [busy, setBusy] = useState(false);
  const [refusal, setRefusal] = useState<Refusal | null>(null);
  const question = notice.question!;
  const answer = async (value: AnswerRequest['value']) => {
    setBusy(true);
    setRefusal(null);
    const result = await answerQuestion(notice.id, value);
    // Taken: the server takes the question away.
    setRefusal(result);
    if (result) setBusy(false);
  };
  const disabled = busy || !online;
  const choices = question.kind === 'yesno' ? [{ value: true, text: t('dashboard.yes') }, { value: false, text: t('dashboard.no') }] : (question.options ?? []).map((option) => ({ value: option, text: option }));
  return (
    <article className="db-notice" data-tone="question" data-testid="question" aria-label={notice.title || notice.text}>
      <MessageCircleQuestion className="db-icon" aria-hidden="true" />
      <div>
        {notice.title && <h2>{notice.title}</h2>}
        {notice.text && <p>{notice.text}</p>}
        {question.kind === 'form' ? (
          <FormFields fields={question.fields ?? []} submit={t('dashboard.send')} disabled={disabled} onSubmit={(values) => void answer(values)} />
        ) : (
          <div className="db-row">
            {choices.map((choice) => (
              <button key={choice.text} type="button" className="db-button" disabled={disabled} onClick={() => void answer(choice.value)}>
                {choice.text}
              </button>
            ))}
          </div>
        )}
        {refusal && <p role="alert">{t(refusal === 'notTaken' ? 'dashboard.questionClosed' : `dashboard.refused.${refusal}`)}</p>}
        {notice.until && online && <small>{t('dashboard.timeLeft', { time: remaining(Date.parse(notice.until) - now, i18n.language) })}</small>}
      </div>
    </article>
  );
}

function NoticeCard({ notice, now, online, onHide }: { notice: Notice; now: number; online: boolean; onHide: () => void }) {
  const { t, i18n } = useTranslation();
  const [busy, setBusy] = useState(false);
  const [refusal, setRefusal] = useState<Refusal | null>(null);
  const acknowledge = async () => {
    setBusy(true);
    setRefusal(await answerQuestion(notice.id, true));
    setBusy(false);
  };
  const Icon = ICONS[notice.level];
  return (
    <article className="db-notice" data-tone={notice.level} data-testid="notice">
      <Icon className="db-icon" aria-hidden="true" />
      <div>
        {notice.level !== 'info' && <span className="sr-only">{t(`dashboard.levels.${notice.level}`)}: </span>}
        {notice.title && <h2>{notice.title}</h2>}
        {notice.text && <p>{notice.text}</p>}
        <small>
          {formatAge(Math.max(0, now - Date.parse(notice.at)), i18n.language)}
          {notice.acknowledged && ` · ${notice.acknowledgedBy ? t('dashboard.acknowledgedBy', { name: notice.acknowledgedBy }) : t('dashboard.acknowledged')}`}
        </small>
        {notice.acknowledge && (
          <div className="db-row">
            <button type="button" className="db-button" disabled={busy || !online} onClick={() => void acknowledge()}>
              {t('dashboard.acknowledge')}
            </button>
          </div>
        )}
        {refusal && !notice.acknowledged && <p role="alert">{t(refusal === 'notTaken' ? 'dashboard.noticeClosed' : `dashboard.refused.${refusal}`)}</p>}
      </div>
      <button type="button" className="db-hide" aria-label={t('dashboard.hide')} title={t('dashboard.hide')} onClick={onHide}>
        <X className="db-icon" aria-hidden="true" />
      </button>
    </article>
  );
}

/** Questions come first, the oldest at the top; then the notices by level, the newest at the top. */
const urgency = (notice: Notice): number => (notice.question ? 3 : { info: 0, warning: 1, alarm: 2 }[notice.level]);

const STORAGE_KEY = 'go-red.dashboard-hidden-notices';

function loadHidden(): string[] {
  try {
    const stored: unknown = JSON.parse(window.sessionStorage.getItem(STORAGE_KEY) ?? '[]');
    return Array.isArray(stored) ? stored.filter((id): id is string => typeof id === 'string') : [];
  } catch {
    return [];
  }
}

/**
 * What flows tell and ask. Hiding a notice is for this browser only and
 * hides, not settles: the headline still counts a warning or an alarm.
 */
export function Notices({ now, online }: { now: number; online: boolean }) {
  const { t } = useTranslation();
  const notices = useLiveStore((state) => state.notices);
  const [hidden, setHidden] = useState(loadHidden);
  useEffect(() => {
    try {
      window.sessionStorage.setItem(STORAGE_KEY, JSON.stringify(hidden.slice(-200)));
    } catch {
      // Then a reload shows them again.
    }
  }, [hidden]);
  const shown = notices.filter((notice) => notice.question || !hidden.includes(notice.id));
  const lasting = notices.filter((notice) => !notice.question && notice.level !== 'info' && hidden.includes(notice.id));
  return (
    <div className="db-notices" role="log" aria-label={t('dashboard.messages')}>
      {[...shown].sort((a, b) => urgency(b) - urgency(a) || (a.question ? 0 : Date.parse(b.at) - Date.parse(a.at))).map((notice) =>
        notice.question ? (
          <QuestionCard key={notice.id} notice={notice} now={now} online={online} />
        ) : (
          <NoticeCard key={notice.id} notice={notice} now={now} online={online} onHide={() => setHidden((ids) => [...ids, notice.id])} />
        )
      )}
      {lasting.length > 0 && (
        <button type="button" className="db-more" onClick={() => setHidden((ids) => ids.filter((id) => !lasting.some((notice) => notice.id === id)))}>
          {t('dashboard.showHidden', { count: lasting.length })}
        </button>
      )}
    </div>
  );
}
