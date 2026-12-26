import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useEscape } from '../hooks/useEscape';
import { useEditable } from '../store/flowStore';

export interface SideTrayProps {
  title: string;
  subtitle?: string;
  swatch?: string;
  testId: string;
  onClose: () => void;
  onDone: () => void;
  doneDisabled?: boolean;
  /** Fields were changed: Escape keeps the tray open. */
  dirty: boolean;
  /** Extra buttons at the left of the footer (Ungroup, Delete). */
  footerStart?: ReactNode;
  children: ReactNode;
}

/**
 * The right-hand tray shell shared by the group and subflow property
 * trays: header with title, scrolling body, Cancel and Done. Escape closes
 * it while nothing was changed. The node edit
 * tray has its own (tabs, validation) but the same geometry.
 */
export function SideTray({ title, subtitle, swatch, testId, onClose, onDone, doneDisabled, dirty, footerStart, children }: SideTrayProps) {
  const { t } = useTranslation();
  const readOnly = !useEditable();
  useEscape(() => {
    if (!dirty) onClose();
  });
  return (
    <div
      className="fixed top-11 bottom-6 right-9 w-96 bg-panel border-l border-line shadow-xl z-30 flex flex-col animate-slide-in-right"
      role="dialog"
      aria-label={title}
      data-testid={testId}
    >
      <div className="flex items-center gap-2 px-3 py-2 border-b border-line">
        {swatch !== undefined && <span className="w-3 h-3 rounded-sm shrink-0 bg-cat-custom" style={swatch ? { backgroundColor: swatch } : undefined} aria-hidden="true" />}
        <div className="flex-1 min-w-0">
          <div className="text-sm font-semibold text-fg truncate">{title}</div>
          {subtitle && <div className="text-2xs text-faint truncate font-mono">{subtitle}</div>}
        </div>
        <button className="text-faint hover:text-muted shrink-0" onClick={onClose} aria-label={t('config.close')}>
          ✕
        </button>
      </div>
      <form
        className="flex-1 overflow-y-auto p-3 space-y-3"
        onSubmit={(event) => {
          event.preventDefault();
          if (!doneDisabled && !readOnly) onDone();
        }}
      >
        {children}
      </form>
      <div className="flex items-center justify-between gap-2 p-3 border-t border-line">
        {footerStart ?? <span />}
        <div className="flex items-center gap-2">
          <button type="button" className="px-3 py-1.5 text-xs text-muted hover:bg-sunken rounded" onClick={onClose}>
            {t('config.cancel')}
          </button>
          <button
            type="button"
            className="px-3 py-1.5 text-xs font-medium bg-accent text-accent-fg rounded hover:bg-accent-strong disabled:opacity-40 disabled:cursor-not-allowed"
            onClick={onDone}
            disabled={doneDisabled || readOnly}
            data-testid={`${testId}-done`}
          >
            {t('config.done')}
          </button>
        </div>
      </div>
    </div>
  );
}
