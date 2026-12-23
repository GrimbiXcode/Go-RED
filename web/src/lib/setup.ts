import type { SetupInfo, SetupRequest } from '../types/generated';
import { clearToken, setToken, setUser } from './auth';

const AUTH_BASE_URL = (import.meta as any).env?.VITE_AUTH_BASE_URL || '/auth';

/** Whether the server lacks access protection (GET /auth/setup); null when it does not say. */
export async function fetchSetup(): Promise<SetupInfo | null> {
  try {
    const response = await fetch(`${AUTH_BASE_URL}/setup`);
    if (!response.ok) return null;
    const info = (await response.json()) as SetupInfo;
    return typeof info?.state === 'string' ? info : null;
  } catch {
    return null;
  }
}

/** Why the first user was not created: a key below auth.setup.errors. */
export type SetupProblem = 'code' | 'done' | 'invalid' | 'busy' | 'failed';

const PROBLEMS: Record<number, SetupProblem> = { 403: 'code', 409: 'done', 422: 'invalid', 429: 'busy' };

/** Creates the first user (POST /auth/setup) and signs in as it. Returns what went wrong, or null. */
export async function createFirstUser(request: SetupRequest): Promise<SetupProblem | null> {
  try {
    const response = await fetch(`${AUTH_BASE_URL}/setup`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(request),
    });
    if (!response.ok) return PROBLEMS[response.status] ?? 'failed';
    const { access_token: token } = await response.json();
    clearToken();
    setToken(token);
    setUser(request.username);
    return null;
  } catch {
    return 'failed';
  }
}
