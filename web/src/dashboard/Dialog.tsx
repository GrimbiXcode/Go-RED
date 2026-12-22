import { useEffect, useId, useRef, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';

/** A modal dialog of the dashboard page; a click beside it or Escape closes it. */
export function Dialog({ title, onClose, testId, children }: { title: string; onClose: () => void; testId: string; children: ReactNode }) {
  const { t } = useTranslation();
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);
  return (
    <dialog ref={dialog} className="db-dialog" onClose={onClose} onClick={(event) => event.target === dialog.current && dialog.current.close()} aria-labelledby={titleId} data-testid={testId}>
      <header>
        <h2 id={titleId}>{title}</h2>
        <button type="button" className="db-button" onClick={() => dialog.current?.close()}>
          {t('dashboard.close')}
        </button>
      </header>
      {children}
    </dialog>
  );
}
