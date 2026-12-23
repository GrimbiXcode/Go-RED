import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ShieldCheck } from 'lucide-react';
import { useEscape } from '../hooks/useEscape';
import { createFirstUser, type SetupProblem } from '../lib/setup';
import type { SetupInfo } from '../types/generated';

interface SetupDialogProps {
  info: SetupInfo;
  /** Runs after the user was created and signed in; defaults to reloading the page. */
  onDone?: () => void;
  /** Leaves without creating a user; missing where the server is locked until there is one. */
  onClose?: () => void;
}

const inputClass = 'w-full px-2 py-1.5 text-sm bg-sunken text-fg border border-line rounded focus:outline-none focus:border-accent';

/** Creates the first user of a server without access protection. A server reachable from the network also asks for the code from its log. */
export function SetupDialog({ info, onDone = () => window.location.reload(), onClose }: SetupDialogProps) {
  const { t } = useTranslation();
  const [code, setCode] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [again, setAgain] = useState('');
  const [problem, setProblem] = useState<SetupProblem | null>(null);
  const [busy, setBusy] = useState(false);
  useEscape(() => {
    if (!username && !password) onClose?.();
  });

  const locked = info.state === 'required';
  const short = password !== '' && [...password].length < info.minPassword;
  const differs = again !== '' && again !== password;
  const ready = (!locked || !!code.trim()) && !!username.trim() && !!password && !short && again === password && !busy;
  const error = differs ? t('auth.setup.errors.differs') : problem ? t(`auth.setup.errors.${problem}`) : '';

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready) return;
    setBusy(true);
    setProblem(null);
    const failed = await createFirstUser({ username: username.trim(), password, ...(locked ? { code: code.trim() } : {}) });
    setBusy(false);
    if (failed) setProblem(failed);
    else onDone();
  };

  const field = (name: 'code' | 'username' | 'password' | 'again', value: string, set: (value: string) => void, type: string, autoComplete: string, hint?: string) => (
    <label className="block space-y-1">
      <span className="text-xs text-muted">{t(`auth.setup.${name}`)}</span>
      <input
        type={type}
        value={value}
        onChange={(event) => {
          setProblem(null);
          set(event.target.value);
        }}
        autoComplete={autoComplete}
        autoFocus={name === (locked ? 'code' : 'username')}
        spellCheck={false}
        className={inputClass}
        data-testid={`setup-${name}`}
      />
      {hint && <span className="block text-xs text-faint">{hint}</span>}
    </label>
  );

  return (
    <div className="fixed inset-0 bg-black/40 flex items-center justify-center z-50 p-4 overflow-y-auto" role="dialog" aria-modal="true" aria-label={t('auth.setup.title')}>
      <form className="bg-panel rounded-md shadow-float w-full max-w-sm" onSubmit={submit} data-testid="setup-dialog">
        <div className="flex items-center gap-2 px-4 py-3 border-b border-line">
          <ShieldCheck className="w-4 h-4 text-accent-text" aria-hidden="true" />
          <h3 className="font-semibold text-sm text-fg">{t('auth.setup.title')}</h3>
        </div>
        <div className="p-4 space-y-3">
          <p className="text-sm text-muted">{t(locked ? 'auth.setup.lockedText' : 'auth.setup.openText')}</p>
          {info.opensNetwork && <p className="text-sm text-muted">{t('auth.setup.opensNetwork')}</p>}
          {locked && field('code', code, setCode, 'text', 'off', t('auth.setup.codeHint'))}
          {field('username', username, setUsername, 'text', 'username')}
          {field('password', password, setPassword, 'password', 'new-password', t('auth.setup.passwordHint', { count: info.minPassword }))}
          {field('again', again, setAgain, 'password', 'new-password')}
          {error && (
            <p className="text-sm text-danger" role="alert" data-testid="setup-error">
              {error}
            </p>
          )}
        </div>
        <div className="flex items-center justify-end gap-3 px-4 py-3 border-t border-line">
          {onClose && (
            <button type="button" className="text-xs text-accent-text hover:underline" onClick={onClose}>
              {t('auth.cancel')}
            </button>
          )}
          <button
            type="submit"
            className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed"
            disabled={!ready}
          >
            {t('auth.setup.submit')}
          </button>
        </div>
      </form>
    </div>
  );
}
