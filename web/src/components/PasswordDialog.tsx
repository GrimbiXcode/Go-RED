import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useAccessStore } from '../lib/access';
import { notify } from '../store/notificationStore';
import { changePassword } from '../utils/api';
import { inputClass } from './config/types';
import { Dialog } from './Dialog';
import { usersError } from '../lib/users';

/** Somebody changes the own password; other logins of the same user end. */
export function PasswordDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const minPassword = useAccessStore((state) => state.access?.minPassword ?? 0);
  const [current, setCurrent] = useState('');
  const [password, setPassword] = useState('');
  const [again, setAgain] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const differs = again !== '' && again !== password;
  const ready = !!current && [...password].length >= minPassword && again === password && !busy;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready) return;
    setBusy(true);
    try {
      await changePassword({ current, password });
      notify('success', t('users.passwordChanged'));
      onClose();
    } catch (reason) {
      setError(usersError(reason));
      setBusy(false);
    }
  };

  const field = (label: string, value: string, set: (value: string) => void, autoComplete: string, hint?: string) => (
    <label className="block text-sm text-fg">
      {label}
      <input
        type="password"
        className={`${inputClass} mt-1`}
        value={value}
        onChange={(event) => {
          setError('');
          set(event.target.value);
        }}
        autoComplete={autoComplete}
      />
      {hint && <span className="block mt-1 text-xs text-muted">{hint}</span>}
    </label>
  );

  return (
    <Dialog title={t('users.ownPassword')} onClose={onClose} size="small" testId="password-dialog" dirty={!!current || !!password}>
      <form className="p-4 space-y-4" onSubmit={(event) => void submit(event)}>
        {field(t('users.currentPassword'), current, setCurrent, 'current-password')}
        {field(t('users.newPassword'), password, setPassword, 'new-password', t('users.passwordHint', { count: minPassword }))}
        {field(t('users.again'), again, setAgain, 'new-password')}
        {(error || differs) && (
          <p className="text-sm text-danger" role="alert">
            {differs ? t('users.differs') : error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" className="px-3 py-1.5 border border-line rounded text-xs font-medium text-fg hover:bg-accent-soft" onClick={onClose}>
            {t('common.cancel')}
          </button>
          <button type="submit" className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed" disabled={!ready}>
            {t('common.save')}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
