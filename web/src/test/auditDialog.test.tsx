import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchAudit: vi.fn(), exportAudit: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { AuditDialog } from '../components/AuditDialog';
import { Header } from '../components/Header';
import de from '../i18n/de';
import en from '../i18n/en';
import { useAccessStore } from '../lib/access';
import { groupAudit } from '../lib/audit';
import { ApiError } from '../utils/api';
import type { AuditEntry } from '../types/generated';

const entry = (id: number, patch: Partial<AuditEntry> = {}): AuditEntry => ({
  id,
  time: `2026-01-02T03:${String(id % 60).padStart(2, '0')}:00Z`,
  user: 'anna',
  via: 'login',
  address: '10.0.0.5',
  action: 'flow.change',
  target: 'f',
  name: 'Energy',
  result: 'ok',
  ...patch,
});
const broker = (...fields: string[]) => ({ changed: [{ id: 'b', type: 'mqtt-broker', name: 'Broker', fields }] });

beforeEach(() => {
  api.fetchAudit.mockReset().mockResolvedValue({ entries: [], more: false, users: [] });
  api.exportAudit.mockReset().mockResolvedValue(undefined);
});
afterEach(() => useAccessStore.setState({ access: null }));

describe('groupAudit', () => {
  it('puts the saves of one sitting together and nothing else', () => {
    const rows = groupAudit([
      entry(30, { user: 'ben' }),
      entry(29, { details: broker('config.port') }),
      entry(25, { details: { ...broker('config.host'), wires: 2 } }),
      entry(10),
      entry(9, { action: 'flow.deploy' }),
      entry(8, { action: 'flow.deploy' }),
    ]);
    expect(rows.map((r) => [r.entry.id, r.count])).toEqual([[30, 1], [29, 2], [10, 1], [9, 1], [8, 1]]);
    expect(rows[1].entry.details).toEqual({ ...broker('config.host', 'config.port'), wires: 2 });
    expect(rows[1].since).toBe(entry(25).time);
  });
});

describe('AuditDialog', () => {
  it('tells who did what, with older entries on demand', async () => {
    api.fetchAudit
      .mockResolvedValueOnce({
        entries: [
          entry(9, { details: broker('config.password') }),
          entry(8, { action: 'flow.delete', result: 'failed', user: undefined, via: 'open', details: { status: 404, error: 'flow not found' } }),
          entry(6, { action: 'message.inject', details: { node: 'i', nodeName: 'Start' } }),
          entry(7, { action: 'later.thing', via: 'server', user: undefined, target: undefined, name: undefined }),
        ],
        more: true,
        users: ['anna'],
      })
      .mockResolvedValueOnce({ entries: [entry(1, { action: 'flow.create' })], more: false, users: ['anna'] });
    render(<AuditDialog onClose={() => undefined} />);
    const rows = await screen.findAllByTestId('audit-entry');
    expect(rows[0]).toHaveTextContent('anna · Changed the flow Energy');
    expect(rows[0]).toHaveTextContent('Changed: Broker (password)');
    expect(rows[1]).toHaveTextContent('Somebody (no login) · Deleted the flow EnergyFailed');
    expect(rows[1]).toHaveTextContent('flow not found');
    expect(rows[1]).not.toHaveTextContent('404');
    expect(rows[2]).toHaveTextContent(/Triggered a node in Energy.*Node: Start$/);
    expect(rows[3]).toHaveTextContent('The server · later.thing');

    fireEvent.click(screen.getByText('Show older entries'));
    await waitFor(() => expect(screen.getAllByTestId('audit-entry')).toHaveLength(5));
    expect(api.fetchAudit).toHaveBeenLastCalledWith(expect.objectContaining({ before: 7 }));
    expect(screen.queryByText('Show older entries')).toBeNull();
  });

  it('filters, and exports what the filter shows', async () => {
    api.fetchAudit.mockResolvedValue({ entries: [entry(1)], more: false, users: ['anna', 'ben'] });
    render(<AuditDialog onClose={() => undefined} />);
    await screen.findByTestId('audit-entry');
    fireEvent.change(screen.getByLabelText('Person'), { target: { value: 'ben' } });
    fireEvent.change(screen.getByLabelText('Area'), { target: { value: 'access' } });
    fireEvent.change(screen.getByLabelText('Period'), { target: { value: 'day' } });
    fireEvent.change(screen.getByLabelText('Result'), { target: { value: 'denied' } });
    await waitFor(() => expect(api.fetchAudit).toHaveBeenLastCalledWith(expect.objectContaining({ user: 'ben', kind: 'access', result: 'denied', from: expect.stringMatching(/Z$/) })));
    await act(async () => fireEvent.click(screen.getByText('Export as CSV')));
    expect(api.exportAudit).toHaveBeenCalledWith(expect.objectContaining({ user: 'ben', kind: 'access', result: 'denied' }));
  });

  it('says when the login may not see it', async () => {
    api.fetchAudit.mockRejectedValue(new ApiError('permission denied', 403));
    render(<AuditDialog onClose={() => undefined} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('You are not allowed to see who did what.');
  });

  it('has a text for every action of the server', () => {
    const source = ['audit.go', 'login.go', 'oidc.go', 'setup.go'].map((file) => readFileSync(resolve(process.cwd(), '../cmd/go-red', file), 'utf8')).join('\n');
    const actions = [...source.matchAll(/"((?:flow|message|subflow|project|library|point|dashboard|context|access|audit)\.[a-zA-Z]+)"/g)].map((m) => m[1]).filter((a) => !/\.(go|db)$/.test(a));
    expect(actions.length).toBeGreaterThan(40);
    for (const texts of [en, de]) {
      for (const action of actions) {
        const [kind, verb] = action.split('.');
        expect((texts.audit.action as Record<string, Record<string, string>>)[kind]?.[verb], action).toBeTruthy();
      }
    }
  });
});

describe('Header', () => {
  const header = () => render(<Header hasFlow hasChanges={false} canDeploy={false} canUndeploy={false} onDeploy={() => undefined} onUndeploy={() => undefined} onAudit={() => undefined} {...({} as any)} />);

  it('offers the audit log to editors only', () => {
    useAccessStore.setState({ access: { editor: true, edit: false, develop: { all: false }, deploy: { all: false }, dashboards: [] } });
    const { unmount } = header();
    fireEvent.click(screen.getByLabelText('Main menu'));
    expect(screen.queryByText('Audit log…')).toBeNull();
    unmount();

    useAccessStore.setState({ access: { editor: true, edit: true, develop: { all: false }, deploy: { all: false }, dashboards: [] } });
    header();
    fireEvent.click(screen.getByLabelText('Main menu'));
    expect(screen.getByText('Audit log…')).toBeInTheDocument();
  });
});
