import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act, waitFor } from '@testing-library/react';
import { authHeaders, clearToken, finishSignIn, getToken, getUser, goToProvider, logout, setToken, useAuthStore, wsProtocols } from '../lib/auth';
import { fetchFlows } from '../utils/api';
import { WebSocketClient } from '../lib/wsClient';
import { TokenPrompt } from '../components/TokenPrompt';

class FakeWebSocket {
  static last: FakeWebSocket | null = null;
  readyState = 0;
  onopen: (() => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onmessage: ((event: { data: unknown }) => void) | null = null;
  constructor(
    public url: string,
    public protocols?: string | string[]
  ) {
    FakeWebSocket.last = this;
  }
  send() {}
  close() {}
}

beforeEach(() => {
  clearToken();
  useAuthStore.setState({ required: false });
});

afterEach(() => {
  vi.unstubAllGlobals();
  clearToken();
});

describe('auth token', () => {
  it('is stored in localStorage and turned into headers and subprotocols', () => {
    expect(getToken()).toBeNull();
    expect(authHeaders()).toEqual({});
    expect(wsProtocols()).toEqual(['gored']);

    setToken('secret-token-1234567890');
    expect(window.localStorage.getItem('go-red.token')).toBe('secret-token-1234567890');
    expect(authHeaders()).toEqual({ Authorization: 'Bearer secret-token-1234567890' });
    expect(wsProtocols()).toEqual(['gored', 'gored.token.secret-token-1234567890']);

    clearToken();
    expect(getToken()).toBeNull();
    expect(window.localStorage.getItem('go-red.token')).toBeNull();
  });

  it('is sent with API requests, and a 401 asks for a token', async () => {
    setToken('secret-token-1234567890');
    const fetchMock = vi.fn(async () => ({ ok: true, status: 200, json: async () => [] }));
    vi.stubGlobal('fetch', fetchMock);
    await fetchFlows();
    const [, options] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect((options.headers as Record<string, string>).Authorization).toBe('Bearer secret-token-1234567890');
    expect(useAuthStore.getState().required).toBe(false);

    vi.stubGlobal('fetch', async () => ({ ok: false, status: 401, statusText: 'Unauthorized', json: async () => ({ error: 'authentication required' }) }));
    await expect(fetchFlows()).rejects.toThrow('authentication required');
    expect(useAuthStore.getState().required).toBe(true);
  });

  it('is offered as a WebSocket subprotocol', () => {
    vi.stubGlobal('WebSocket', FakeWebSocket);
    setToken('secret-token-1234567890');
    const client = new WebSocketClient();
    client.connect('ws://test/ws');
    expect(FakeWebSocket.last?.protocols).toEqual(['gored', 'gored.token.secret-token-1234567890']);
    client.close();
  });
});

describe('TokenPrompt', () => {
  it('stays hidden until a token is required, then stores what the user enters', async () => {
    vi.stubGlobal('fetch', async () => ({ ok: true, status: 200, json: async () => ({}) }));
    const onDone = vi.fn();
    render(<TokenPrompt onDone={onDone} />);
    expect(screen.queryByTestId('token-prompt')).not.toBeInTheDocument();

    act(() => useAuthStore.getState().setRequired(true));
    const input = await screen.findByTestId('token-input');
    expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled();
    fireEvent.change(input, { target: { value: '  my-token-1234567890  ' } });
    fireEvent.submit(screen.getByTestId('token-prompt'));

    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(getToken()).toBe('my-token-1234567890');
    expect(useAuthStore.getState().required).toBe(false);
    expect(screen.queryByTestId('token-prompt')).not.toBeInTheDocument();
  });

  it('refuses a wrong token without storing it, and offers no login where there are no users', async () => {
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      if (url === '/auth/login') return { ok: true, status: 200, json: async () => ({}) };
      expect(url).toBe('/api/me');
      const right = (init?.headers as Record<string, string>).Authorization === 'Bearer right';
      return { ok: right, status: right ? 200 : 401, json: async () => ({}) };
    });
    const onDone = vi.fn();
    render(<TokenPrompt onDone={onDone} />);
    act(() => useAuthStore.getState().setRequired(true));
    fireEvent.change(await screen.findByTestId('token-input'), { target: { value: 'wrong' } });
    expect(screen.queryByTestId('login-switch')).toBeNull();
    fireEvent.submit(screen.getByTestId('token-prompt'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong access token.');
    expect(getToken()).toBeNull();
    expect(onDone).not.toHaveBeenCalled();
    fireEvent.change(screen.getByTestId('token-input'), { target: { value: 'right' } });
    fireEvent.submit(screen.getByTestId('token-prompt'));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(getToken()).toBe('right');
  });
});

/** A fake server with users: GET /auth/login offers credentials, POST /auth/token accepts admin/secret. */
function usersServer() {
  const calls: { url: string; init?: RequestInit }[] = [];
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    calls.push({ url, init });
    if (url === '/auth/login') {
      return { ok: true, status: 200, json: async () => ({ type: 'credentials', prompts: [] }) };
    }
    if (url === '/auth/token') {
      const form = new URLSearchParams(String(init?.body));
      if (form.get('username') === 'admin' && form.get('password') === 'secret' && form.get('client_id') === 'node-red-editor' && form.get('grant_type') === 'password') {
        return { ok: true, status: 200, json: async () => ({ access_token: 'session-token', expires_in: 604800, token_type: 'Bearer' }) };
      }
      return { ok: false, status: 403, json: async () => ({ error: 'invalid user name or password' }) };
    }
    if (url === '/auth/revoke') {
      return { ok: true, status: 200, json: async () => ({}) };
    }
    throw new Error(`unexpected request ${url}`);
  });
  return calls;
}

describe('TokenPrompt with users', () => {
  it('asks for user name and password and stores the token it gets', async () => {
    usersServer();
    const onDone = vi.fn();
    render(<TokenPrompt onDone={onDone} />);
    act(() => useAuthStore.getState().setRequired(true));

    fireEvent.change(await screen.findByTestId('login-username'), { target: { value: 'admin' } });
    fireEvent.change(screen.getByTestId('login-password'), { target: { value: 'wrong' } });
    fireEvent.submit(screen.getByTestId('token-prompt'));
    expect(await screen.findByTestId('login-error')).toHaveTextContent('Wrong user name or password.');
    expect(onDone).not.toHaveBeenCalled();

    fireEvent.change(screen.getByTestId('login-password'), { target: { value: 'secret' } });
    fireEvent.submit(screen.getByTestId('token-prompt'));
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(getToken()).toBe('session-token');
    expect(getUser()).toBe('admin');
    expect(authHeaders()).toEqual({ Authorization: 'Bearer session-token' });
  });

  it('can switch to the static token', async () => {
    usersServer();
    render(<TokenPrompt onDone={vi.fn()} />);
    act(() => useAuthStore.getState().setRequired(true));
    fireEvent.click(await screen.findByTestId('login-switch'));
    expect(screen.getByTestId('token-input')).toBeInTheDocument();
  });

  it('signs out: the server forgets the token, and so does the editor', async () => {
    const calls = usersServer();
    setToken('session-token');
    await logout();
    const revoke = calls.find((call) => call.url === '/auth/revoke');
    expect(new URLSearchParams(String(revoke?.init?.body)).get('token')).toBe('session-token');
    expect(getToken()).toBeNull();
    expect(getUser()).toBeNull();
  });
});

describe('sign-in through a provider', () => {
  const oidc = { name: 'Authelia', url: '/auth/oidc/login' };
  const answer = (body: object, status = 200) => ({ ok: status < 400, status, json: async () => body });

  it('is a button, alone or beside user name and password', async () => {
    let body: object = { type: 'strategy', prompts: [], oidc };
    vi.stubGlobal('fetch', async () => answer(body));
    const only = render(<TokenPrompt />);
    act(() => useAuthStore.getState().setRequired(true));
    expect(await screen.findByRole('button', { name: 'Sign in with Authelia' })).toBeInTheDocument();
    expect(screen.queryByTestId('login-username')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Continue' })).toBeNull();
    fireEvent.click(screen.getByTestId('login-switch'));
    expect(screen.getByTestId('token-input')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Back' }));
    expect(screen.getByTestId('login-provider')).toBeInTheDocument();
    only.unmount();

    body = { type: 'credentials', prompts: [], oidc };
    render(<TokenPrompt />);
    expect(await screen.findByTestId('login-provider')).toBeInTheDocument();
    expect(screen.getByTestId('login-username')).toBeInTheDocument();
  });

  it('comes back to the same page and fetches the token once', async () => {
    window.history.replaceState(null, '', '/flow/a?x=1');
    const go = vi.fn();
    goToProvider(oidc, go);
    expect(go).toHaveBeenCalledWith('/auth/oidc/login?next=%2Fflow%2Fa%3Fx%3D1');

    const fetchMock = vi.fn(async () => answer({ access_token: 'via-provider', user: 'ada@example.com' }));
    vi.stubGlobal('fetch', fetchMock);
    await finishSignIn();
    expect(fetchMock).not.toHaveBeenCalled();
    window.history.replaceState(null, '', '/flow/a?x=1#signed-in');
    await finishSignIn();
    expect(getToken()).toBe('via-provider');
    expect(getUser()).toBe('ada@example.com');
    expect(window.location.pathname + window.location.search + window.location.hash).toBe('/flow/a?x=1');
    window.history.replaceState(null, '', '/');
  });

  it('signs out at the provider, too', async () => {
    setToken('via-provider');
    vi.stubGlobal('fetch', async () => answer({ logoutUrl: 'https://id.example/end' }));
    expect(await logout()).toBe('https://id.example/end');
    expect(getToken()).toBeNull();
  });
});
