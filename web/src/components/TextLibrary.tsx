import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { saveTextToLibrary } from '../store/editorActions';
import { useLibraryStore } from '../store/libraryStore';
import type { LibraryKind } from '../utils/api';
import { LibraryDialog } from './LibraryDialog';

/** Node types whose text the library keeps, and the property that holds it. */
export const TEXT_LIBRARIES: Record<string, { kind: LibraryKind; property: string }> = {
  function: { kind: 'functions', property: 'code' },
  template: { kind: 'templates', property: 'template' },
};

export interface TextLibraryProps {
  kind: LibraryKind;
  text: string;
  /** Suggested name when saving. */
  name: string;
  onLoad: (text: string) => void;
}

/** Load and save buttons for a function's code or a template. */
export function TextLibrary({ kind, text, name, onLoad }: TextLibraryProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const read = useLibraryStore((state) => state.read);
  const button = 'text-xs text-accent-text hover:underline disabled:opacity-40 disabled:no-underline';
  return (
    <div className="flex gap-4 mt-4">
      <button type="button" className={button} onClick={() => setOpen(true)}>
        {t('library.open')}
      </button>
      <button type="button" className={button} onClick={() => void saveTextToLibrary(kind, text, name)} disabled={text.trim() === ''}>
        {t('library.saveText')}
      </button>
      {open && <LibraryDialog kind={kind} onClose={() => setOpen(false)} onPick={async (path) => onLoad((await read(kind, path)).text || '')} />}
    </div>
  );
}
