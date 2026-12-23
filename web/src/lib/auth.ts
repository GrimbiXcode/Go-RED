import { create } from 'zustand';

/**
 * Access token handling: the static token of -auth-token, or the token a
 * user gets at POST /auth/token when the server has adminAuth users.
 *
 * The token lives in localStorage so a reload keeps the session; REST calls
 * send it as a bearer header and the WebSocket handshake as a subprotocol
 * (browsers cannot set headers there). A 401 from the server flips
 * `required`, which shows the TokenPrompt dialog: a user name and password
 * when GET /auth/login offers credentials, a button when it names a sign-in
 * provider, the token otherwise.
 */

const TOKEN_KEY = 'go-red.token';
const USER_KEY = 'go-red.user';
/** The fragment the server adds when it sends the browser back from the provider. */
const SIGNED_IN = '#signed-in';
const AUTH_BASE_URL = (import.meta as any).env?.VITE_AUTH_BASE_URL || '/auth';
const API_BASE_URL = (import.meta as any).env?.VITE_API_BASE_URL || '/api';
export const WS_PROTOCOL = 'gored';
export const WS_TOKEN_PROTOCOL_PREFIX = 'gored.token.';

let memoryToken: string | null = null;

/** The stored token, or null when none is set. */
export function getToken(): string | null {
  if (memoryToken === null) {
    try {
      memoryToken = window.localStorage.getItem(TOKEN_KEY) ?? '';
    } catch {
      memoryToken = '';
    }
  }
  return memoryToken || null;
}

export function setToken(token: string): void {
  memoryToken = token;
  try {
    window.localStorage.setItem(TOKEN_KEY, token);
  } catch {
    // localStorage may be unavailable; the token still works for this page.
  }
}

export function clearToken(): void {
  memoryToken = '';
  try {
    window.localStorage.removeItem(TOKEN_KEY);
    window.localStorage.removeItem(USER_KEY);
  } catch {
    // ignore
  }
}

/** The user signed in with name and password, or null (no login, or the static token). */
export function getUser(): string | null {
  try {
    return window.localStorage.getItem(USER_KEY) || null;
  } catch {
    return null;
  }
}

/** Remembers the name of who signed in, for display. */
export function setUser(user: string): void {
  try {
    window.localStorage.setItem(USER_KEY, user);
  } catch {
    // ignore
  }
}

/** The provider that signs in (OpenID Connect), and where that starts. */
export interface SignInProvider {
  name: string;
  url: string;
}

/** How the server can be logged in to besides the access token. */
export interface LoginOptions {
  users: boolean;
  provider?: SignInProvider;
}

/** Asks the server how to log in (GET /auth/login). */
export async function fetchLoginOptions(): Promise<LoginOptions> {
  try {
    const response = await fetch(`${AUTH_BASE_URL}/login`);
    const body = response.ok ? await response.json() : null;
    return { users: body?.type === 'credentials', provider: body?.oidc?.url ? body.oidc : undefined };
  } catch {
    return { users: false };
  }
}

/** Goes to the provider, which sends the browser back to this page. */
export function goToProvider(provider: SignInProvider, go: (url: string) => void = (url) => window.location.assign(url)): void {
  const { pathname, search } = window.location;
  go(`${provider.url}?next=${encodeURIComponent(pathname + search)}`);
}

/** Back from the provider: fetches the token. Runs before anything else asks the server. */
export async function finishSignIn(): Promise<void> {
  if (window.location.hash !== SIGNED_IN) return;
  window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search);
  try {
    const response = await fetch(`${AUTH_BASE_URL}/oidc/token`, { method: 'POST' });
    if (!response.ok) return;
    const { access_token: token, user } = await response.json();
    setToken(token);
    setUser(user);
  } catch {
    // The first request that is refused asks again.
  }
}

/** Whether the server knows the token. What it may do does not matter here: only a 401 means no. */
export async function checkToken(token: string): Promise<boolean> {
  const response = await fetch(`${API_BASE_URL}/me`, { headers: { Authorization: `Bearer ${token}` } });
  if (response.status >= 500) throw new Error(`checking the token failed with status ${response.status}`);
  return response.status !== 401;
}

/** Thrown by login for a wrong user name or password. */
export class LoginFailed extends Error {
  constructor() {
    super('login failed');
    this.name = 'LoginFailed';
  }
}

/** Logs in with user name and password (POST /auth/token) and stores the token. */
export async function login(username: string, password: string): Promise<void> {
  const body = new URLSearchParams({ client_id: 'node-red-editor', grant_type: 'password', scope: '*', username, password });
  const response = await fetch(`${AUTH_BASE_URL}/token`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body,
  });
  if (response.status === 403) throw new LoginFailed();
  if (!response.ok) throw new Error(`login failed with status ${response.status}`);
  const { access_token: token } = await response.json();
  if (typeof token !== 'string' || !token) throw new Error('login answered without a token');
  setToken(token);
  setUser(username);
}

/** Ends the session on the server (POST /auth/revoke) and forgets the token. Returns where to sign out at the provider, too. */
export async function logout(): Promise<string | undefined> {
  const token = getToken();
  let provider: string | undefined;
  if (token) {
    try {
      const response = await fetch(`${AUTH_BASE_URL}/revoke`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', Authorization: `Bearer ${token}` },
        body: new URLSearchParams({ token }),
      });
      provider = (await response.json())?.logoutUrl;
    } catch {
      // The token is forgotten here either way.
    }
  }
  clearToken();
  return provider;
}

/** Signs out and starts over. */
export async function signOut(): Promise<void> {
  const provider = await logout();
  if (provider) window.location.assign(provider);
  else window.location.reload();
}

/** Authorization header for REST calls, if a token is stored. */
export function authHeaders(): Record<string, string> {
  const token = getToken();
  return token ? { Authorization: `Bearer ${token}` } : {};
}

/** Subprotocols for the WebSocket handshake: the editor's protocol, plus the token when there is one. */
export function wsProtocols(): string[] {
  const token = getToken();
  return token ? [WS_PROTOCOL, `${WS_TOKEN_PROTOCOL_PREFIX}${token}`] : [WS_PROTOCOL];
}

interface AuthState {
  /** The server answered 401: the user has to enter a token. */
  required: boolean;
  /** The user asked for it and may go back. */
  optional: boolean;
  setRequired: (required: boolean) => void;
}

export const useAuthStore = create<AuthState>((set) => ({
  required: false,
  optional: false,
  setRequired: (required) => set({ required, optional: false }),
}));

/** Offers to log in where that is not needed. */
export function offerLogin(): void {
  useAuthStore.setState({ required: true, optional: true });
}

/** Called by the API layer when a request came back unauthorized. */
export function authRequired(): void {
  useAuthStore.getState().setRequired(true);
}
