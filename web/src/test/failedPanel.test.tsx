import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchFailed: vi.fn(), fetchFailedMessage: vi.fn(), resendFailed: vi.fn(), deleteFailed: vi.fn(), updateFlow: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { FailedPanel } from '../components/FailedPanel';
import { SidebarTabs } from '../components/SidebarTabs';
import de from '../i18n/de';
import en from '../i18n/en';
import { useFlowStore } from '../store/flowStore';
import { useNotificationStore } from '../store/notificationStore';
import { useRuntimeStore } from '../store/runtimeStore';
import { ApiError } from '../utils/api';
import type { FailedMessage, Flow } from '../types/generated';

const message = (id: string, patch: Partial<FailedMessage> = {}): FailedMessage => ({
  id,
  at: '2026-01-02T03:04:05Z',
  nodeId: 'n1',
  nodeName: 'Store',
  nodeType: 'sql insert',
  error: 'no connection',
  preview: `value ${id}`,
  ...patch,
});
const flow = (keepFailed?: string): Flow =>
  ({ id: 'f', name: 'Plant', description: '', nodes: {}, connections: [], status: 'running', config: { maxConcurrency: 0, environment: {}, keepFailed } }) as unknown as Flow;

beforeEach(() => {
  api.fetchFailed.mockReset().mockResolvedValue({ total: 2, messages: [message('9', { leftOut: ['res'] }), message('4', { nodeId: 'sub/inner', topic: 'press', resent: 2, underWay: true })] });
  api.fetchFailedMessage.mockReset().mockResolvedValue(message('9', { msg: { payload: { temp: 21 } } }));
  api.resendFailed.mockReset().mockResolvedValue({ sent: 1, left: 0 });
  api.deleteFailed.mockReset().mockResolvedValue(undefined);
  useFlowStore.setState({ flow: flow('unhandled'), subflow: null });
  useRuntimeStore.setState({ failed: {} });
  useNotificationStore.setState({ toasts: [] });
});
afterEach(() => {
  vi.restoreAllMocks();
});

const rows = () => screen.findAllByTestId('failed-message');
const toasts = () => useNotificationStore.getState().toasts.map((n) => n.message);

describe('FailedPanel', () => {
  it('shows what failed, where and why, and the content on demand', async () => {
    const onOpen = vi.fn();
    render(<FailedPanel onOpen={onOpen} />);
    const [first, second] = await rows();
    expect(screen.getByTestId('failed-count')).toHaveTextContent('2 messages');
    expect(within(first).getByTestId('failed-error')).toHaveTextContent('no connection');
    expect(within(second).getByText('press')).toBeInTheDocument();
    expect(within(second).getByText('sent again 2 times')).toBeInTheDocument();
    expect(within(second).getByRole('button', { name: 'Send again' })).toBeDisabled();

    fireEvent.click(within(first).getByRole('button', { name: 'Show the message' }));
    const content = await within(first).findByTestId('failed-content');
    expect(content).toHaveTextContent('payload');
    expect(content).toHaveTextContent('msg.res');
    expect(api.fetchFailedMessage).toHaveBeenCalledWith('f', '9');

    fireEvent.click(within(second).getByRole('button', { name: 'Store' }));
    expect(onOpen).toHaveBeenCalledWith({ kind: 'flow', id: 'f', name: 'Plant' }, 'sub');
  });

  it('sends again and deletes, one or all', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false);
    render(<FailedPanel onOpen={vi.fn()} />);
    const [first] = await rows();
    fireEvent.click(within(first).getByRole('button', { name: 'Send again' }));
    await waitFor(() => expect(api.resendFailed).toHaveBeenCalledWith('f', '9'));
    fireEvent.click(within(first).getByRole('button', { name: 'Delete' }));
    expect(confirm).toHaveBeenCalled();
    expect(api.deleteFailed).not.toHaveBeenCalled();
    confirm.mockReturnValue(true);
    fireEvent.click(within(first).getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(api.deleteFailed).toHaveBeenCalledWith('f', '9'));

    api.resendFailed.mockResolvedValue({ sent: 3, left: 1 });
    fireEvent.click(screen.getByRole('button', { name: 'Send all again' }));
    await waitFor(() => expect(toasts()).toHaveLength(2));
    expect(toasts()[0]).toBe('3 messages sent again');
    expect(toasts()[1]).toContain('1 message was not sent');
    fireEvent.click(screen.getByRole('button', { name: 'Delete all' }));
    await waitFor(() => expect(api.deleteFailed).toHaveBeenLastCalledWith('f', undefined));
  });

  it('says why a message cannot be sent', async () => {
    render(<FailedPanel onOpen={vi.fn()} />);
    const [first] = await rows();
    api.resendFailed.mockRejectedValueOnce(new ApiError('flow is not deployed: f', 409));
    fireEvent.click(within(first).getByRole('button', { name: 'Send again' }));
    await waitFor(() => expect(toasts()).toContain('The flow is not running. Deploy it first.'));
    api.resendFailed.mockRejectedValueOnce(new ApiError('node not found: Store', 404));
    fireEvent.click(within(first).getByRole('button', { name: 'Send again' }));
    await waitFor(() => expect(toasts()).toContain('The node is no longer in the running flow.'));
  });

  it('reads the list again when the server says that it changed, and more on demand', async () => {
    api.fetchFailed.mockResolvedValue({ total: 3, messages: [message('9'), message('4')] });
    render(<FailedPanel onOpen={vi.fn()} />);
    await rows();
    api.fetchFailed.mockResolvedValue({ total: 3, messages: [message('2')] });
    fireEvent.click(screen.getByRole('button', { name: 'Show older ones' }));
    await waitFor(async () => expect(await rows()).toHaveLength(3));
    expect(api.fetchFailed).toHaveBeenLastCalledWith('f', '4');
    expect(screen.queryByRole('button', { name: 'Show older ones' })).toBeNull();

    api.fetchFailed.mockResolvedValue({ total: 0, messages: [] });
    act(() => useRuntimeStore.getState().applyFailed('f', 0));
    expect(await screen.findByText('No failed messages')).toBeInTheDocument();
  });

  it('can switch keeping on', async () => {
    api.fetchFailed.mockResolvedValue({ total: 0, messages: [] });
    useFlowStore.setState({ flow: flow() });
    render(<FailedPanel onOpen={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: 'Keep them' }));
    expect(useFlowStore.getState().flow?.config?.keepFailed).toBe('unhandled');
    expect(screen.getByText('Takes effect when you deploy the flow.')).toBeInTheDocument();
    await waitFor(() => expect(api.fetchFailed).toHaveBeenCalled());
  });

  it('shows the number on its tab', () => {
    const tab = (badge?: number) => ({ id: 'failed', label: 'Failed', icon: null, content: null, badge });
    const { rerender } = render(<SidebarTabs tabs={[tab(120)]} activeTabId={null} onSelectTab={vi.fn()} />);
    expect(screen.getByTestId('sidebar-badge-failed')).toHaveTextContent('99+');
    rerender(<SidebarTabs tabs={[tab(0)]} activeTabId={null} onSelectTab={vi.fn()} />);
    expect(screen.queryByTestId('sidebar-badge-failed')).toBeNull();
  });

  it('has the same texts in both languages', () => {
    expect(Object.keys(de.failed)).toEqual(Object.keys(en.failed));
  });
});
