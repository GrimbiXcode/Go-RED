import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { X } from 'lucide-react';
import { useEscape } from '../hooks/useEscape';

export interface DialogProps {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  testId?: string;
  size?: 'small' | 'medium' | 'wide' | 'full';
  /** Something was entered: Escape and a click outside no longer close the dialog. */
  dirty?: boolean;
}

const SIZES = { small: 'max-w-md max-h-[80vh]', medium: 'max-w-2xl max-h-[80vh]', wide: 'max-w-4xl max-h-[80vh]', full: 'max-w-7xl h-full' };

/** Modal frame: title bar, scrolling body, optional footer; Escape and a click outside close it while nothing was entered. */
export function Dialog({ title, onClose, children, footer, testId, size = 'medium', dirty = false }: DialogProps) {
  const { t } = useTranslation();
  const dismiss = () => {
    if (!dirty) onClose();
  };
  useEscape(dismiss);
  return (
    <div className={`fixed inset-0 bg-black/40 flex items-start justify-center z-50 ${size === 'full' ? 'p-2 sm:p-6' : 'p-4 pt-16'}`} role="dialog" aria-modal="true" aria-label={title} onClick={dismiss}>
      <div className={`bg-panel rounded-md shadow-float w-full ${SIZES[size]} flex flex-col`} onClick={(event) => event.stopPropagation()} data-testid={testId}>
        <div className="flex items-center justify-between px-4 py-3 border-b border-line">
          <h3 className="font-semibold text-sm text-fg">{title}</h3>
          <button className="text-faint hover:text-muted" onClick={onClose} aria-label={t('common.close')}>
            <X className="w-4 h-4" aria-hidden="true" />
          </button>
        </div>
        <div className="flex-1 min-h-0 overflow-y-auto">{children}</div>
        {footer && <div className="flex items-center justify-end gap-2 px-4 py-3 border-t border-line">{footer}</div>}
      </div>
    </div>
  );
}
