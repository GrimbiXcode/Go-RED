import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { projectError } from '../../lib/project';
import { useProjectStore } from '../../store/projectStore';
import type { ProjectRemote } from '../../types/generated';
import { Dialog } from '../Dialog';
import { inputClass } from '../config/types';
import { plainButton, primaryButton } from './styles';

/** Address and login of the Git server; the server tries them before it keeps them. */
export function RemoteForm({ remote, onClose }: { remote?: ProjectRemote; onClose: () => void }) {
  const { t } = useTranslation();
  const connect = useProjectStore((state) => state.connect);
  const [url, setUrl] = useState(remote?.url ?? '');
  const [username, setUsername] = useState(remote?.username ?? '');
  const [token, setToken] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const dirty = url !== (remote?.url ?? '') || username !== (remote?.username ?? '') || token !== '';

  const submit = async () => {
    setBusy(true);
    setError('');
    try {
      await connect({ url: url.trim(), username: username.trim() || undefined, token: token.trim() || undefined });
      onClose();
    } catch (reason) {
      setError(projectError(reason));
      setBusy(false);
    }
  };

  const field = (id: string, label: string, value: string, onChange: (value: string) => void, props: React.InputHTMLAttributes<HTMLInputElement>) => (
    <label className="block text-xs text-muted" htmlFor={id}>
      <span className="block mb-1">{label}</span>
      <input id={id} className={`${inputClass} text-fg`} value={value} onChange={(event) => onChange(event.target.value)} autoComplete="off" spellCheck={false} {...props} />
    </label>
  );

  return (
    <Dialog title={t('project.server')} onClose={onClose} testId="project-remote" size="small" dirty={dirty}>
      <form
        className="p-4 flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          void submit();
        }}
      >
        {field('project-url', t('project.url'), url, setUrl, { type: 'text', inputMode: 'url', autoFocus: true, required: true, placeholder: 'https://github.com/me/flows.git' })}
        <div className="grid sm:grid-cols-2 gap-3">
          {field('project-user', t('project.username'), username, setUsername, { type: 'text' })}
          {field('project-token', t('project.token'), token, setToken, { type: 'password', autoComplete: 'new-password', placeholder: remote?.hasToken ? '••••••••' : undefined })}
        </div>
        {error && (
          <div className="text-xs text-danger-text" role="alert">
            {error}
          </div>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" className={plainButton} onClick={onClose}>
            {t('common.cancel')}
          </button>
          <button type="submit" className={primaryButton} disabled={busy || !url.trim()}>
            {t('project.connectNow')}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
