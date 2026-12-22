import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Dialog } from '../Dialog';
import { inputClass } from '../config/types';
import { StopWarning } from './StopWarning';
import { plainButton, primaryButton } from './styles';
import type { LeaveQuestion } from './useProjectActions';

/** Before the project becomes another state: a version of what is in none, and what stops running. */
export function LeavePrompt({ question, onCancel }: { question: LeaveQuestion; onCancel: () => void }) {
  const { t } = useTranslation();
  const [message, setMessage] = useState('');
  const { title, changes, suggestion, stops, go } = question;
  return (
    <Dialog title={title} onClose={onCancel} testId="project-leave" size="small" dirty={message.trim() !== ''}>
      <form
        className="p-4 flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          go(message);
        }}
      >
        {changes > 0 && (
          <label className="text-xs text-fg">
            <span className="block mb-1 text-warn-text">● {t('project.changes', { count: changes })}</span>
            <input
              type="text"
              autoFocus
              className={inputClass}
              value={message}
              maxLength={500}
              onChange={(event) => setMessage(event.target.value)}
              placeholder={suggestion}
              aria-label={t('versions.message')}
            />
          </label>
        )}
        <StopWarning names={stops} />
        <div className="flex justify-end gap-2">
          <button type="button" className={plainButton} onClick={onCancel}>
            {t('common.cancel')}
          </button>
          <button type="submit" className={primaryButton} autoFocus={changes === 0}>
            {t(changes > 0 ? 'project.saveAndGo' : 'project.go')}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
