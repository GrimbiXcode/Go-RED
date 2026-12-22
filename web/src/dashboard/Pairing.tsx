import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { PairingResult, PairingStart } from '../types/generated';

const RETRY_MS = 10_000;

async function post<T>(path: string, body: unknown): Promise<{ status: number; body: T | null }> {
  const response = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  return { status: response.status, body: response.ok ? ((await response.json()) as T) : null };
}

/**
 * Shows a code that somebody types into the editor (Main menu, Devices), and
 * waits for the approval. No password is entered on the device. A code that
 * runs out is replaced, so a screen on the wall can just wait.
 */
export function Pairing({ onToken }: { onToken: (token: string) => void }) {
  const { t } = useTranslation();
  const [code, setCode] = useState('');
  const [failed, setFailed] = useState(false);
  const latest = useRef(onToken);
  latest.current = onToken;

  useEffect(() => {
    let ended = false;
    let timer: ReturnType<typeof setTimeout>;
    let start: PairingStart | null = null;
    const step = async () => {
      let wait = RETRY_MS;
      let ok = true;
      try {
        if (!start) {
          start = (await post<PairingStart>('/auth/device', {})).body;
          ok = !!start;
        } else {
          const { status, body } = await post<PairingResult>('/auth/device/token', { secret: start.secret });
          if (ended) return;
          if (body?.token) return latest.current(body.token);
          if (status === 404) start = null;
          ok = !!body || status === 404;
        }
        if (ok) wait = start ? start.interval * 1000 : 0;
      } catch {
        ok = false;
      }
      if (ended) return;
      setFailed(!ok);
      if (start) setCode(start.code);
      timer = setTimeout(() => void step(), wait);
    };
    void step();
    return () => {
      ended = true;
      clearTimeout(timer);
    };
  }, []);

  return (
    <div className="space-y-3 text-sm">
      <p className="text-muted">{t('dashboard.pairing.text')}</p>
      <p className="db-code" data-testid="pairing-code" aria-live="polite">
        {code ? `${code.slice(0, 3)}-${code.slice(3)}` : '…'}
      </p>
      <p className="text-muted" role="status">
        {failed ? t('dashboard.pairing.failed') : t('dashboard.pairing.waiting')}
      </p>
    </div>
  );
}
