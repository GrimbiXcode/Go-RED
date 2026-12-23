import { useEffect, useState, type ComponentProps } from 'react';
import { fetchSetup } from '../lib/setup';
import { useAuthStore } from '../lib/auth';
import type { SetupInfo } from '../types/generated';
import { SetupDialog } from './SetupDialog';
import { TokenPrompt } from './TokenPrompt';

/** What a page shows when the server wants a login: the form for the first user where there is none yet, else the sign-in dialog. */
export function SignIn(props: ComponentProps<typeof TokenPrompt>) {
  const required = useAuthStore((state) => state.required);
  const [setup, setSetup] = useState<SetupInfo | null | undefined>();

  useEffect(() => {
    if (!required) return;
    let cancelled = false;
    void fetchSetup().then((info) => !cancelled && setSetup(info));
    return () => {
      cancelled = true;
    };
  }, [required]);

  if (!required || setup === undefined) return null;
  return setup?.state === 'required' ? <SetupDialog info={setup} onDone={props.onDone} /> : <TokenPrompt {...props} />;
}
