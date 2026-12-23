import { useEffect, useState, type ComponentType, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { KeyRound } from 'lucide-react';
import { checkToken, clearToken, fetchLoginOptions, goToProvider, login, LoginFailed, setToken, useAuthStore, type LoginOptions } from '../lib/auth';

interface TokenPromptProps {
  /** Runs after a token was stored; defaults to reloading the page so every request and the socket use it. */
  onDone?: () => void;
  /** Runs before the page is left, to keep what is not saved. */
  onLeave?: () => void;
  /** Another way in, for a page that has one: pairing the device with a code. */
  pairing?: ComponentType<{ onToken: (token: string) => void }>;
}

const inputClass = 'w-full px-2 py-1.5 text-sm bg-sunken text-fg border border-line rounded focus:outline-none focus:border-accent';
const linkClass = 'text-xs text-accent-text hover:underline';

/**
 * Asks how to get in after a request came back unauthorized: a user name
 * and password when the server has users (adminAuth), a button for its
 * sign-in provider, the access token otherwise (-auth-token). A server with
 * logins may also have a static token, so the user can switch to it.
 */
export function TokenPrompt({ onDone = () => window.location.reload(), onLeave, pairing: Pairing }: TokenPromptProps) {
  const { t } = useTranslation();
  const required = useAuthStore((state) => state.required);
  const optional = useAuthStore((state) => state.optional);
  const setRequired = useAuthStore((state) => state.setRequired);
  const [options, setOptions] = useState<LoginOptions | null>(null);
  /** The user would rather enter a token; without another way in, that is the only one. */
  const [wantsToken, setWantsToken] = useState(false);
  const [pair, setPair] = useState(false);
  const [value, setValue] = useState('');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!required || options !== null) return;
    let cancelled = false;
    fetchLoginOptions().then((o) => {
      if (!cancelled) setOptions(o);
    });
    return () => {
      cancelled = true;
    };
  }, [required, options]);

  if (!required || options === null) return null;

  const { users, provider } = options;
  const hasLogin = users || !!provider;
  const byToken = wantsToken || !hasLogin;

  const finish = () => {
    onLeave?.();
    setRequired(false);
    onDone();
  };

  const enter = (token: string) => {
    clearToken(); // and the name of whoever was signed in
    setToken(token);
    finish();
  };

  const submitToken = async (event: FormEvent) => {
    event.preventDefault();
    const token = value.trim();
    if (!token || busy) return;
    setBusy(true);
    setError('');
    try {
      if (await checkToken(token)) enter(token);
      else setError(t('auth.tokenFailed'));
    } catch {
      setError(t('auth.loginError'));
    }
    setBusy(false);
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

  const credentials = users && !byToken;
  const canSubmit = credentials ? !!username.trim() && !!password && !busy : !!value.trim() && !busy;

  return (
    <div className="fixed inset-0 bg-black/40 flex items-center justify-center z-50 p-4" role="dialog" aria-modal="true" aria-label={t('auth.title')}>
      <form className="bg-panel rounded-md shadow-float w-full max-w-sm" onSubmit={credentials ? submitLogin : submitToken} data-testid="token-prompt">
        <div className="flex items-center gap-2 px-4 py-3 border-b border-line">
          <KeyRound className="w-4 h-4 text-accent-text" aria-hidden="true" />
          <h3 className="font-semibold text-sm text-fg">{t('auth.title')}</h3>
        </div>
        <div className="p-4 space-y-3">
          {pair && Pairing ? (
            <Pairing onToken={enter} />
          ) : !byToken ? (
            <>
              {provider && (
                <button
                  type="button"
                  autoFocus={!users}
                  className={`w-full px-3 py-2 rounded text-sm font-medium ${users ? 'border border-line text-fg hover:bg-sunken' : 'bg-accent text-accent-fg hover:bg-accent-strong'}`}
                  onClick={() => {
                    onLeave?.();
                    goToProvider(provider);
                  }}
                  data-testid="login-provider"
                >
                  {t('auth.provider', { name: provider.name })}
                </button>
              )}
              {users && (
                <>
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
                </>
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
          {error && !pair && (
            <p className="text-sm text-danger" role="alert" data-testid="login-error">
              {error}
            </p>
          )}
        </div>
        <div className="flex items-center justify-between gap-2 px-4 py-3 border-t border-line">
          <span className="flex flex-wrap gap-x-4 gap-y-1">
            {(pair || hasLogin) && (
              <button
                type="button"
                className={linkClass}
                onClick={() => {
                  setError('');
                  if (pair) setPair(false);
                  else setWantsToken(!wantsToken);
                }}
                data-testid="login-switch"
              >
                {pair ? t('auth.back') : !byToken ? t('auth.useToken') : users ? t('auth.useLogin') : t('auth.back')}
              </button>
            )}
            {Pairing && !pair && (
              <button type="button" className={linkClass} onClick={() => setPair(true)} data-testid="login-pair">
                {t('auth.pair')}
              </button>
            )}
            {optional && (
              <button type="button" className={linkClass} onClick={() => setRequired(false)}>
                {t('auth.cancel')}
              </button>
            )}
          </span>
          {!pair && (byToken || users) && (
            <button
              type="submit"
              className="px-3 py-1.5 bg-accent text-accent-fg rounded hover:bg-accent-strong text-xs font-medium disabled:opacity-50 disabled:cursor-not-allowed"
              disabled={!canSubmit}
            >
              {t('auth.submit')}
            </button>
          )}
        </div>
      </form>
    </div>
  );
}
