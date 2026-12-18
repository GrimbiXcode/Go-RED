import { useEffect, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { KeyRound } from 'lucide-react';
import { fetchLoginMethod, login, LoginFailed, setToken, useAuthStore, type LoginMethod } from '../lib/auth';

interface TokenPromptProps {
  /** Runs after a token was stored; defaults to reloading the page so every request and the socket use it. */
  onDone?: () => void;
}

const inputClass = 'w-full px-2 py-1.5 text-sm bg-sunken text-fg border border-line rounded focus:outline-none focus:border-accent';

/**
 * Asks how to get in after a request came back unauthorized: a user name
 * and password when the server has users (adminAuth), the access token
 * otherwise (-auth-token). A server with users may also have a static
 * token, so the user can switch to it.
 */
export function TokenPrompt({ onDone = () => window.location.reload() }: TokenPromptProps) {
  const { t } = useTranslation();
  const required = useAuthStore((state) => state.required);
  const setRequired = useAuthStore((state) => state.setRequired);
  const [method, setMethod] = useState<LoginMethod | null>(null);
  const [value, setValue] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!required || method !== null) return;
    let cancelled = false;
    fetchLoginMethod().then((m) => {
      if (!cancelled) setMethod(m);
    });
    return () => {
      cancelled = true;
    };
  }, [required, method]);

  if (!required || method === null) return null;

  const finish = () => {
    setRequired(false);
    onDone();
  };

  const submitToken = (event: FormEvent) => {
    event.preventDefault();
    const token = value.trim();
    if (!token) return;
    setToken(token);
    finish();
  };

  const submitLogin = async (event: FormEvent) => {
    event.preventDefault();
    if (!username.trim() || !password) return;
    setBusy(true);
    setError('');
    try {
      await login(username.trim(), password);
      finish();
    } catch (err) {
      setError(err instanceof LoginFailed ? t('auth.loginFailed') : t('auth.loginError'));
      setBusy(false);
    }
  };

  const credentials = method === 'credentials';
  const canSubmit = credentials ? !!username.trim() && !!password && !busy : !!value.trim();

  return (
    <div className="fixed inset-0 bg-black/40 flex items-center justify-center z-50 p-4" role="dialog" aria-label={t('auth.title')}>
      <form className="bg-panel rounded-md shadow-float w-full max-w-sm" onSubmit={credentials ? submitLogin : submitToken} data-testid="token-prompt">
        <div className="flex items-center gap-2 px-4 py-3 border-b border-line">
          <KeyRound className="w-4 h-4 text-accent-text" aria-hidden="true" />
          <h3 className="font-semibold text-sm text-fg">{t('auth.title')}</h3>
        </div>
        <div className="p-4 space-y-3">
          {credentials ? (
            <>
              <p className="text-sm text-muted">{t('auth.loginText')}</p>
              <input
                type="text"
                autoFocus
                autoComplete="username"
                value={username}
                onChange={(event) => setUsername(event.target.value)}
                placeholder={t('auth.username')}
                aria-label={t('auth.username')}
                className={inputClass}
                data-testid="login-username"
              />
              <input
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                placeholder={t('auth.password')}
                aria-label={t('auth.password')}
                className={inputClass}
                data-testid="login-password"
              />
              {error && (
                <p className="text-sm text-danger" role="alert" data-testid="login-error">
                  {error}
                </p>
              )}
            </>
          ) : (
            <>
              <p className="text-sm text-muted">{t('auth.text')}</p>
              <input
                type="password"
                autoFocus
                autoComplete="current-password"
                value={value}
                onChange={(event) => setValue(event.target.value)}
                placeholder={t('auth.placeholder')}
                aria-label={t('auth.placeholder')}
                className={inputClass}
                data-testid="token-input"
              />
            </>
          )}
        </div>
        <div className="flex items-center justify-between gap-2 px-4 py-3 border-t border-line">
          <button
            type="button"
            className="text-xs text-accent-text hover:underline"
            onClick={() => {
              setError('');
              setMethod(credentials ? 'token' : 'credentials');
            }}
            data-testid="login-switch"
          >
            {credentials ? t('auth.useToken') : t('auth.useLogin')}
          </button>
          <button
            type="submit"
            className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed"
            disabled={!canSubmit}
          >
            {t('auth.submit')}
          </button>
        </div>
      </form>
    </div>
  );
}
