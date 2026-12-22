import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Dialog } from '../Dialog';
import { inputClass } from '../config/types';
import { plainButton, primaryButton } from './styles';

/** The name of a branch that starts at a version. */
export function BranchHere({ from, onCreate, onClose }: { from: string; onCreate: (name: string) => void; onClose: () => void }) {
  const { t } = useTranslation();
  const [name, setName] = useState('');
  return (
    <Dialog title={t('project.newBranch')} onClose={onClose} testId="project-branch-here" size="small" dirty={name !== ''}>
      <form
        className="p-4 flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          if (name.trim()) onCreate(name.trim());
        }}
      >
        <div className="text-xs text-muted truncate">{from}</div>
        <input
          type="text"
          autoFocus
          className={inputClass}
          value={name}
          onChange={(event) => setName(event.target.value)}
          aria-label={t('project.newBranch')}
          placeholder={t('project.newBranch')}
          spellCheck={false}
          maxLength={200}
        />
        <div className="flex justify-end gap-2">
          <button type="button" className={plainButton} onClick={onClose}>
            {t('common.cancel')}
          </button>
          <button type="submit" className={primaryButton} disabled={!name.trim()}>
            {t('project.create')}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
