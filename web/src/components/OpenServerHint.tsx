import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ShieldAlert } from 'lucide-react';
import { fetchSetup } from '../lib/setup';
import type { SetupInfo } from '../types/generated';
import { SetupDialog } from './SetupDialog';

/** Status bar button of a server without access protection, which only this computer reaches: creates the first user. */
export function OpenServerHint() {
  const { t } = useTranslation();
  const [setup, setSetup] = useState<SetupInfo | null>(null);
  const [open, setOpen] = useState(false);

  useEffect(() => {
    let cancelled = false;
    void fetchSetup().then((info) => !cancelled && setSetup(info));
    return () => {
      cancelled = true;
    };
  }, []);

  if (setup?.state !== 'open') return null;
  return (
    <>
      <button type="button" className="flex items-center gap-1 text-warn-text hover:underline whitespace-nowrap" title={t('auth.setup.hint')} onClick={() => setOpen(true)} data-testid="setup-open">
        <ShieldAlert className="w-3 h-3" aria-hidden="true" />
        {t('auth.setup.title')}
      </button>
      {open && <SetupDialog info={setup} onClose={() => setOpen(false)} />}
    </>
  );
}
