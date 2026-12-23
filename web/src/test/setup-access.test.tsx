import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { OpenServerHint } from '../components/OpenServerHint';
import { SetupDialog } from '../components/SetupDialog';
import { SignIn } from '../components/SignIn';
import { clearToken, getToken, getUser, useAuthStore } from '../lib/auth';
import type { SetupInfo } from '../types/generated';

const PASSWORD = 'a long password';
let sent: unknown[];

/** A server in the given state; POST /auth/setup answers with status. */
function server(info: SetupInfo | null, status = 200) {
  sent = [];
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    if (url === '/auth/setup' && init?.method === 'POST') {
      sent.push(JSON.parse(String(init.body)));
      return { ok: status === 200, status, json: async () => ({ access_token: 'first-token' }) };
    }
    if (url === '/auth/setup') return { ok: !!info, status: info ? 200 : 404, json: async () => info };
    return { ok: true, status: 200, json: async () => ({}) };
  });
}

function fill(values: Record<string, string>) {
  for (const [name, value] of Object.entries(values)) fireEvent.change(screen.getByTestId(`setup-${name}`), { target: { value } });
}

beforeEach(() => {
  clearToken();
  useAuthStore.setState({ required: false, optional: false });
});
afterEach(() => {
  vi.unstubAllGlobals();
  clearToken();
});

describe('SignIn', () => {
  it('asks for the first user and the code while the server is locked', async () => {
    server({ state: 'required', minPassword: 12 });
    const onDone = vi.fn();
    render(<SignIn onDone={onDone} />);
    expect(screen.queryByRole('dialog')).toBeNull();
    act(() => useAuthStore.getState().setRequired(true));
    await screen.findByTestId('setup-dialog');
    expect(screen.queryByTestId('token-prompt')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Cancel' })).toBeNull();

    fill({ username: 'ada', password: PASSWORD, again: PASSWORD });
    const submit = screen.getByRole('button', { name: 'Create user' });
    expect(submit).toBeDisabled(); // no code yet
    fill({ code: ' ABCDE-FGHJK ' });
    fireEvent.click(submit);
    await waitFor(() => expect(onDone).toHaveBeenCalledTimes(1));
    expect(sent).toEqual([{ code: 'ABCDE-FGHJK', username: 'ada', password: PASSWORD }]);
    expect([getToken(), getUser()]).toEqual(['first-token', 'ada']);
  });

  it.each([null, { state: 'none', minPassword: 12 } as SetupInfo])('shows the normal sign-in otherwise (%j)', async (info) => {
    server(info);
    render(<SignIn />);
    act(() => useAuthStore.getState().setRequired(true));
    expect(await screen.findByTestId('token-prompt')).toBeInTheDocument();
  });
});

describe('SetupDialog', () => {
  const info: SetupInfo = { state: 'open', minPassword: 12, opensNetwork: true };

  it('needs a long password typed twice, and no code on an open server', () => {
    server(info);
    render(<SetupDialog info={info} onClose={() => {}} />);
    expect(screen.queryByTestId('setup-code')).toBeNull();
    expect(screen.getByText(/After its next restart/)).toBeInTheDocument();
    const submit = screen.getByRole('button', { name: 'Create user' });
    fill({ username: 'ada', password: 'short', again: 'short' });
    expect(submit).toBeDisabled();
    fill({ password: PASSWORD, again: 'another password' });
    expect(submit).toBeDisabled();
    expect(screen.getByRole('alert')).toHaveTextContent('The passwords differ.');
    fill({ again: PASSWORD });
    expect(submit).toBeEnabled();
  });

  it.each([
    [403, /Wrong setup code/],
    [409, /already set up/],
    [422, /does not accept/],
    [429, /Too many attempts/],
    [500, /could not be created/],
  ])('says why nothing was created (%i)', async (status, text) => {
    server(info, status);
    const onDone = vi.fn();
    render(<SetupDialog info={info} onDone={onDone} />);
    fill({ username: 'ada', password: PASSWORD, again: PASSWORD });
    fireEvent.click(screen.getByRole('button', { name: 'Create user' }));
    expect(await screen.findByRole('alert')).toHaveTextContent(text);
    expect(onDone).not.toHaveBeenCalled();
    expect(getToken()).toBeNull();
  });
});

describe('OpenServerHint', () => {
  it('shows only on an open server and opens the dialog', async () => {
    server({ state: 'open', minPassword: 12 });
    render(<OpenServerHint />);
    fireEvent.click(await screen.findByTestId('setup-open'));
    expect(screen.getByTestId('setup-dialog')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByTestId('setup-dialog')).toBeNull();
  });

  it('stays away from a protected server', async () => {
    server({ state: 'none', minPassword: 12 });
    await act(async () => void render(<OpenServerHint />));
    expect(screen.queryByTestId('setup-open')).toBeNull();
  });
});
