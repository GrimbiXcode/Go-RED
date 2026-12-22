import { useEffect, useId, useRef, useState, type ReactNode, type SyntheticEvent } from 'react';
import { useTranslation } from 'react-i18next';

/** What somebody would have to type again; a search or a chosen file is not. */
const isInput = (target: EventTarget) => !(target as HTMLElement).matches('[type=search], [type=file]');

interface DialogProps {
  title: string;
  onClose: () => void;
  testId: string;
  /** It is for typing: a click beside it does nothing, and what was typed is not dropped without asking. */
  input?: boolean;
  children: ReactNode;
}

/** A modal dialog of the dashboard page; a click beside it or Escape closes it. */
export function Dialog({ title, onClose, testId, input = false, children }: DialogProps) {
  const { t } = useTranslation();
  const dialog = useRef<HTMLDialogElement>(null);
  const typed = useRef(false);
  const [asked, setAsked] = useState(false);
  const titleId = useId();
  useEffect(() => {
    if (dialog.current && !dialog.current.open) dialog.current.showModal();
  }, []);
  /** Whether to stay open and ask first. */
  const ask = () => {
    if (!input || !typed.current || asked) return false;
    setAsked(true);
    return true;
  };
  return (
    <dialog
      ref={dialog}
      className="db-dialog"
      onClose={onClose}
      onCancel={(event) => event.target === dialog.current && ask() && event.preventDefault()}
      onClick={(event) => !input && event.target === dialog.current && dialog.current.close()}
      onChange={(event: SyntheticEvent) => {
        if (!isInput(event.target)) return;
        typed.current = true;
        setAsked(false);
      }}
      aria-labelledby={titleId}
      data-testid={testId}
    >
      <header>
        <h2 id={titleId}>{title}</h2>
        <button type="button" className="db-button" onClick={() => !ask() && dialog.current?.close()}>
          <span aria-live="polite">{t(asked ? 'dashboard.dropInput' : 'dashboard.close')}</span>
        </button>
      </header>
      {children}
    </dialog>
  );
}
