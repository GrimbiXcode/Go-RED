import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Trash2 } from 'lucide-react';
import type { LibraryKind } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { useLibraryStore } from '../store/libraryStore';
import { notify } from '../store/notificationStore';
import { inputClass } from './config/types';
import { Dialog } from './Dialog';

export interface LibraryDialogProps {
  kind: LibraryKind;
  onClose: () => void;
  /** Uses an entry; the dialog closes when it succeeds. */
  onPick: (path: string) => Promise<void>;
  /** Entries can be looked at and deleted, but not used (no flow is open). */
  disabled?: boolean;
}

/** Lists the entries of one library, to use or delete them. */
export function LibraryDialog({ kind, onClose, onPick, disabled }: LibraryDialogProps) {
  const { t } = useTranslation();
  const entries = useLibraryStore((state) => state.entries[kind]);
  const load = useLibraryStore((state) => state.load);
  const removeEntry = useLibraryStore((state) => state.remove);
  const [filter, setFilter] = useState('');
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    load(kind).catch((reason) => setError(errorMessage(reason)));
  }, [kind, load]);

  const pick = async (path: string) => {
    try {
      await onPick(path);
      onClose();
    } catch (reason) {
      notify('error', t('library.loadFailed', { message: errorMessage(reason) }));
    }
  };

  const remove = async (path: string) => {
    if (!window.confirm(t('library.confirmDelete', { name: path }))) return;
    try {
      await removeEntry(kind, path);
    } catch (reason) {
      notify('error', t('library.deleteFailed', { message: errorMessage(reason) }));
    }
  };

  const shown = (entries || []).filter((entry) => entry.path.toLowerCase().includes(filter.trim().toLowerCase()));

  return (
    <Dialog title={t(`library.title.${kind}`)} onClose={onClose} testId="library-dialog">
      <div className="p-3 border-b border-line">
        <input type="search" autoFocus className={inputClass} value={filter} onChange={(event) => setFilter(event.target.value)} placeholder={t('library.filter')} aria-label={t('library.filter')} />
      </div>
      {error && <div className="px-4 py-3 text-xs text-danger-text">{error}</div>}
      {entries && shown.length === 0 && <div className="px-4 py-3 text-xs text-muted">{t(entries.length === 0 ? `library.empty.${kind}` : 'library.noMatch')}</div>}
      <ul>
        {shown.map((entry) => {
          const cut = entry.path.lastIndexOf('/') + 1;
          return (
            <li key={entry.path} className="flex items-center gap-2 px-4 border-b border-line hover:bg-accent-soft">
              <button className="flex-1 min-w-0 py-2 text-left text-sm text-fg truncate disabled:opacity-50" onClick={() => void pick(entry.path)} disabled={disabled} data-testid="library-entry">
                <span className="text-faint">{entry.path.slice(0, cut)}</span>
                {entry.path.slice(cut)}
              </button>
              {!entry.example && (
                <button className="p-1 rounded text-faint hover:text-danger-text" onClick={() => void remove(entry.path)} aria-label={t('library.delete', { name: entry.path })}>
                  <Trash2 className="w-3.5 h-3.5" aria-hidden="true" />
                </button>
              )}
            </li>
          );
        })}
      </ul>
    </Dialog>
  );
}
