import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { ServerWatch, filterLog } from '../components/ServerWatch';
import { KEPT, addWatched, nothingWatched } from '../utils/fleetWatch';
import type { DebugMessage, FleetWatchMessage, LogEntry } from '../types/generated';

class FakeSocket {
  static all: FakeSocket[] = [];
  static get last() {
    return FakeSocket.all[FakeSocket.all.length - 1];
  }
  onmessage: ((event: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  closed = false;
  constructor(readonly url: string) {
    FakeSocket.all.push(this);
  }
  close() {
    this.closed = true;
  }
  send(message: Partial<FleetWatchMessage>) {
    act(() => this.onmessage?.({ data: JSON.stringify(message) }));
  }
}

const line = (id: number, text: string, level = 'INFO', attributes = ''): LogEntry => ({ id, time: '2026-12-02T08:00:00Z', level, text, attributes });
const message = (id: string, payload: unknown): DebugMessage => ({ id, flowId: 'press', nodeId: 'd', nodeName: 'Out', nodeType: 'debug', level: 'debug', payload, timestamp: '2026-12-02T08:00:00Z' }) as DebugMessage;
const flows = [
  { id: 'old', name: 'Old', status: 'draft' },
  { id: 'press', name: 'Press', status: 'running' },
];
const open = (what: 'log' | 'debug') => render(<ServerWatch server={{ id: 'id 1', name: 'Line 1' }} what={what} flows={flows} onClose={() => undefined} />);
const connected = (n: number) => waitFor(() => expect(FakeSocket.all).toHaveLength(n));
const state = () => screen.getByTestId('watch-state').dataset.state;

let status = 200;
beforeEach(() => {
  FakeSocket.all = [];
  status = 200;
  vi.stubGlobal('WebSocket', FakeSocket);
  vi.stubGlobal('fetch', vi.fn(async () => new Response('{}', { status })));
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('ServerWatch', () => {
  it('shows the log as it comes, by level and text', async () => {
    const { unmount } = open('log');
    await connected(1);
    expect(FakeSocket.last.url).toContain('/api/fleet/servers/id%201/watch?what=log');
    FakeSocket.last.send({ type: 'entries', log: [line(1, 'details', 'DEBUG'), line(2, 'started'), line(3, 'no answer', 'ERROR', 'flow=press')] });
    expect(state()).toBe('live');
    expect(screen.getAllByTestId('watch-line').map((l) => l.textContent)).toEqual([expect.stringContaining('started'), expect.stringContaining('flow=press')]);
    fireEvent.change(screen.getByLabelText('Level'), { target: { value: 'DEBUG' } });
    expect(screen.getAllByTestId('watch-line')).toHaveLength(3);
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'PRESS' } });
    expect(screen.getAllByTestId('watch-line')).toHaveLength(1);
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: '' } });

    fireEvent.click(screen.getByRole('button', { name: 'Pause' }));
    FakeSocket.last.send({ type: 'entries', log: [line(4, 'later')], missed: 7 });
    expect(screen.queryByText('later')).toBeNull();
    expect(screen.getByText('Paused, 1 new entry')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }));
    expect(screen.getByText('later')).toBeInTheDocument();
    expect(screen.getByText(/7 entries came too fast/)).toBeInTheDocument();
    const socket = FakeSocket.last;
    unmount();
    expect(socket.closed).toBe(true);
  });

  it('shows the debug output of the flow that is chosen', async () => {
    open('debug');
    await connected(1);
    expect(FakeSocket.last.url).toContain('what=debug&flow=press');
    FakeSocket.last.send({ type: 'entries', debug: [message('a', 'hello')] });
    expect(screen.getByTestId('debug-message')).toHaveTextContent('hello');
    fireEvent.change(screen.getByLabelText('Flow'), { target: { value: 'old' } });
    await connected(2);
    expect(FakeSocket.all[0].closed).toBe(true);
    expect(FakeSocket.last.url).toContain('flow=old');
    expect(screen.queryByTestId('debug-message')).toBeNull();
    FakeSocket.last.send({ type: 'end', reason: 'gone' });
    expect(screen.getByRole('status')).toHaveTextContent('no longer exists');
  });

  it('comes back after a lost connection without showing lines twice', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    open('log');
    await connected(1);
    FakeSocket.last.send({ type: 'entries', log: [line(1, 'one')] });
    FakeSocket.last.send({ type: 'end', reason: 'offline' });
    expect(state()).toBe('offline');
    expect(screen.getByText('one')).toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(3100));
    await connected(2);
    FakeSocket.last.send({ type: 'entries', log: [line(1, 'one'), line(2, 'two')] });
    expect(screen.getAllByTestId('watch-line')).toHaveLength(2);

    // What the server refuses is not asked for again.
    FakeSocket.last.send({ type: 'end', reason: 'denied' });
    expect(screen.getByRole('status')).toHaveTextContent('does not allow this');
    await act(() => vi.advanceTimersByTimeAsync(30_000));
    expect(FakeSocket.all).toHaveLength(2);
  });

  it('says that it is not allowed', async () => {
    status = 403;
    open('log');
    expect(await screen.findByText('You are not allowed to see this.')).toBeInTheDocument();
    expect(FakeSocket.all).toHaveLength(0);
  });
});

describe('addWatched', () => {
  it('keeps the newest entries', () => {
    const many = Array.from({ length: KEPT + 5 }, (_, i) => line(i, 'x'));
    const got = addWatched(nothingWatched, { type: 'entries', log: many });
    expect(got.log).toHaveLength(KEPT);
    expect(got.log[0].id).toBe(5);
    expect(got.count).toBe(KEPT + 5);
  });
  it('takes levels in between for the one below', () => {
    expect(filterLog([line(1, 'a', 'WARN+2'), line(2, 'b', 'INFO')], 'WARN', '')).toHaveLength(1);
  });
});
