import { create } from 'zustand';
import type { Access } from '../types/generated';
import { authHeaders, authRequired } from './auth';
import { HOME_DASHBOARD } from './points';

/** The last answer of the server about this login. */
export const useAccessStore = create<{ access: Access | null }>(() => ({ access: null }));

/** What the login may do. Only the server decides; pages use this to hide what would be refused. */
export async function fetchAccess(): Promise<Access | null> {
  try {
    const response = await fetch('/api/me', { headers: authHeaders() });
    if (response.status === 401) authRequired();
    if (!response.ok) return null;
    const access = (await response.json()) as Access;
    if (!Array.isArray(access?.dashboards)) return null;
    useAccessStore.setState({ access });
    return access;
  } catch {
    return null;
  }
}

/** Sends somebody who may only see dashboards from the editor to the first of them. */
export async function leaveEditorIfClosed(go: (url: string) => void = (url) => window.location.replace(url)): Promise<void> {
  const access = await fetchAccess();
  if (!access || access.editor) return;
  if (access.anonymous) return authRequired();
  go(`/d/${encodeURIComponent(access.dashboards[0]?.id ?? HOME_DASHBOARD)}`);
}
