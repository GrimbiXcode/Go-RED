import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import '../i18n';
import i18n from 'i18next';
import { authEn } from '../i18n/auth';
import { dashboardEn } from '../i18n/dashboard';
import { conditionOf } from '../dashboard/condition';
import { ASK_MS, HOLD_MS, KEY_REST_MS } from '../dashboard/controls';
import { DashboardApp } from '../dashboard/DashboardApp';
import { useLiveStore } from '../dashboard/live';
import type { LiveMessage, PointCommand, PointControl, PointState } from '../types/generated';

const NOW = Date.parse('2026-01-02T12:00:00.000Z');

function operable(control: PointControl, patch: Partial<PointState> = {}): PointState {
  const kind = ({ switch: 'boolean', slider: 'number', select: 'text', button: 'auto', form: 'auto' } as const)[control.kind];
  return {
    path: 'p',
    name: 'Lamp',
    kind,
    value: null,
    updatedAt: new Date(NOW).toISOString(),
    staleAfter: 0,
    level: 'normal',
    active: true,
    listening: true,
    defined: true,
    definition: { path: 'p', kind, limits: {}, control },
    ...patch,
  };
}
const command = (patch: Partial<PointCommand> = {}): PointCommand => ({ id: 1, value: true, at: new Date(NOW).toISOString(), status: 'pending', timeout: 5, ...patch });

class FakeSocket {
  static last: FakeSocket;
  onmessage: ((event: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  close = vi.fn();
  constructor() {
    FakeSocket.last = this;
  }
}

/** Answers the commands; the dashboard request always succeeds. */
const answer = vi.fn();
const fetchMock = vi.fn(async (url: string, init?: RequestInit) => (init?.method === 'POST' ? answer(url, init) : { ok: true, status: 200 }));
const sent = () => answer.mock.calls.map(([, init]) => JSON.parse(init.body));
const say = (type: LiveMessage['type'], point: PointState) =>
  act(() =>
    FakeSocket.last.onmessage?.({
      data: JSON.stringify({
        type,
        serverTime: new Date(Date.now()).toISOString(),
        dashboard: { id: 'home', name: '', revision: 1, sections: [{ id: 's', name: '', tiles: [{ id: 't', point: 'p', size: 'small' }] }] },
        points: [point],
      }),
    })
  );
const tick = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms));
async function show(point: PointState) {
  render(<DashboardApp id="home" />);
  await tick();
  say('snapshot', point);
}
const note = () => screen.getByTestId('tile-note');

beforeEach(() => {
  vi.useFakeTimers({ now: NOW });
  i18n.addResourceBundle('en', 'translation', { auth: authEn, dashboard: dashboardEn }, true, true);
  vi.stubGlobal('WebSocket', FakeSocket);
  vi.stubGlobal('fetch', fetchMock);
  answer.mockReset().mockResolvedValue({ ok: true, status: 202, json: async () => operable({ kind: 'button' }) });
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('a switch', () => {
  const off = (patch: Partial<PointState> = {}, control: Partial<PointControl> = {}) => operable({ kind: 'switch', ...control }, { value: false, ...patch });
  const toggle = () => screen.getByRole('switch', { name: 'Lamp' });

  it('waits until the device confirms and never claims to be on before', async () => {
    answer.mockResolvedValue({ ok: true, status: 202, json: async () => off({ command: command() }) });
    await show(off());
    expect(toggle()).toHaveAttribute('aria-checked', 'false');
    fireEvent.click(toggle());
    fireEvent.click(toggle());
    expect(toggle()).toHaveAttribute('aria-checked', 'mixed');
    await tick();
    expect(sent()).toEqual([{ point: 'p', value: true, issuedAt: new Date(NOW).toISOString() }]);
    expect(answer.mock.calls[0][0]).toBe('/api/dashboards/home/commands');
    expect(toggle()).toHaveTextContent('Switching…');
    expect(note()).toHaveTextContent('Waiting for the device');
    expect(screen.getByTestId('tile-pending')).toBeInTheDocument();
    fireEvent.click(toggle());
    expect(sent()).toHaveLength(1);

    say('points', off({ value: true, command: command({ status: 'confirmed' }) }));
    expect(toggle()).toHaveAttribute('aria-checked', 'true');
    expect(note()).toBeEmptyDOMElement();
    expect(screen.queryByTestId('tile-pending')).toBeNull();
  });

  it('does not let a late response undo what the socket said', async () => {
    let respond = (_: object) => {};
    answer.mockReturnValue(new Promise((resolve) => (respond = resolve)));
    await show(off());
    fireEvent.click(toggle());
    say('points', off({ value: true, command: command({ status: 'confirmed' }) }));
    respond({ ok: true, status: 202, json: async () => off({ command: command() }) });
    await tick();
    expect(toggle()).toHaveAttribute('aria-checked', 'true');
  });

  it('falls back and says for a while that nothing was confirmed', async () => {
    await show(off({ command: command({ status: 'unconfirmed', at: new Date(NOW - 5000).toISOString() }) }));
    expect(toggle()).toHaveAttribute('aria-checked', 'false');
    expect(note()).toHaveTextContent('Not confirmed, still Off');
    await tick(21_000);
    expect(note()).toBeEmptyDOMElement();
  });

  it('says that an unknown state is unknown and switches on', async () => {
    await show(off({ value: null }, { noFeedback: true }));
    expect(toggle()).toHaveTextContent('Unknown');
    expect(toggle()).toHaveAttribute('aria-checked', 'mixed');
    expect(note()).toHaveTextContent('No feedback from the device');
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('All is well');
    fireEvent.click(toggle());
    expect(sent()[0].value).toBe(true);
  });

  it('is locked without a listening flow and without a connection', async () => {
    await show(off({ listening: false }));
    expect(toggle()).toBeDisabled();
    expect(note()).toHaveTextContent('No running flow takes commands');
    say('points', off());
    expect(toggle()).toBeEnabled();
    act(() => FakeSocket.last.onclose?.());
    expect(toggle()).toBeDisabled();
    expect(useLiveStore.getState().status).toBe('offline');
  });

  it.each([
    [403, 'You are not allowed to operate this.'],
    [409, 'Not carried out. Please try again.'],
    [400, 'This value is not possible.'],
    [500, 'No answer from the server.'],
  ])('says for a while why the server refused (%i)', async (status, text) => {
    answer.mockResolvedValue({ ok: false, status, json: async () => ({ error: 'internal words' }) });
    await show(off());
    fireEvent.click(toggle());
    await tick();
    expect(note()).toHaveTextContent(text);
    expect(toggle()).toHaveAttribute('aria-checked', 'false');
    await tick(7000);
    expect(note()).toBeEmptyDOMElement();
  });

  it('gives up on a silent server and does not try again', async () => {
    answer.mockImplementation((_url, init) => new Promise((_, reject) => init.signal.addEventListener('abort', () => reject(new Error('aborted')))));
    await show(off());
    fireEvent.click(toggle());
    await tick(5000);
    expect(note()).toHaveTextContent('not certain that the command arrived');
    await tick(15_000);
    expect(sent()).toHaveLength(1);
  });

  it('asks first when it is guarded, and takes the question back', async () => {
    await show(off({}, { guard: 'confirm' }));
    fireEvent.click(toggle());
    expect(toggle()).toHaveTextContent('Really “On”?');
    await tick(ASK_MS);
    expect(toggle()).toHaveTextContent('Off');
    fireEvent.click(toggle());
    expect(sent()).toHaveLength(0);
    fireEvent.click(toggle());
    expect(sent()).toHaveLength(1);
  });

  it('wants to be held when it is guarded that way; the keyboard presses twice', async () => {
    await show(off({}, { guard: 'hold' }));
    const button = screen.getByRole('button', { name: 'Hold for “On”' });
    fireEvent.pointerDown(button);
    await tick(HOLD_MS - 100);
    fireEvent.pointerUp(button);
    fireEvent.click(button, { detail: 1 });
    await tick(HOLD_MS);
    expect(sent()).toHaveLength(0);
    fireEvent.pointerDown(button);
    await tick(HOLD_MS);
    expect(sent()).toHaveLength(1);
    fireEvent.click(button);
    expect(button).toHaveTextContent('Press again to confirm');
    fireEvent.click(button);
    expect(sent()).toHaveLength(2);
  });

  it('does not fire when it is locked while it is held', async () => {
    await show(off({}, { guard: 'hold' }));
    fireEvent.pointerDown(screen.getByRole('button', { name: 'Hold for “On”' }));
    say('points', off({ listening: false }, { guard: 'hold' }));
    await tick(HOLD_MS);
    expect(sent()).toHaveLength(0);
  });
});

describe('a button', () => {
  it('triggers once and says that it was sent', async () => {
    const button = (patch: Partial<PointState> = {}) => operable({ kind: 'button', label: 'Open', noFeedback: true }, patch);
    answer.mockResolvedValue({ ok: true, status: 202, json: async () => button({ command: command({ status: 'sent' }) }) });
    await show(button());
    fireEvent.click(screen.getByRole('button', { name: 'Open' }));
    fireEvent.click(screen.getByRole('button', { name: 'Open' }));
    await tick();
    expect(sent()).toMatchObject([{ value: true }]);
    expect(note()).toHaveTextContent('Sent');
    fireEvent.click(screen.getByRole('button', { name: 'Lamp' }));
    expect(screen.getByTestId('command-log')).toHaveTextContent('Open, 0 sec. ago, sent, no feedback');
  });

  it('is no missing value while a flow listens', () => {
    expect(conditionOf(operable({ kind: 'button' }), NOW)).toBe('current');
    expect(conditionOf(operable({ kind: 'button' }, { listening: false }), NOW)).toBe('empty');
    expect(conditionOf(operable({ kind: 'switch' }), NOW)).toBe('empty');
  });
});

describe('a slider', () => {
  const heat = (value: number, control: Partial<PointControl> = {}, patch: Partial<PointState> = {}) =>
    operable({ kind: 'slider', max: 30, step: 0.5, ...control }, { value, definition: { path: 'p', kind: 'number', unit: '°C', limits: {}, control: { kind: 'slider', max: 30, step: 0.5, ...control } }, ...patch });
  const slider = () => screen.getByRole('slider', { name: 'Lamp' });
  /** input while it moves, the DOM's change when it is let go. */
  const move = (value: number) => fireEvent.input(slider(), { target: { value: String(value) } });
  const letGo = () => act(() => void slider().dispatchEvent(new Event('change', { bubbles: true })));

  it('sends where it is let go, not on the way, and is not moved meanwhile', async () => {
    await show(heat(20));
    fireEvent.pointerDown(slider());
    move(21);
    move(23.5);
    say('points', heat(19));
    expect(slider()).toHaveValue('23.5');
    expect(screen.getByTestId('tile-value')).toHaveTextContent('23.5°C');
    expect(sent()).toHaveLength(0);
    letGo();
    expect(sent()).toMatchObject([{ value: 23.5 }]);
    say('points', heat(19, {}, { command: command({ value: 23.5 }) }));
    await tick();
    expect(slider()).toHaveValue('23.5');
    expect(note()).toHaveTextContent('Waiting for the device: 23.5 °C');
    say('points', heat(19, {}, { command: command({ value: 23.5, status: 'unconfirmed' }) }));
    expect(slider()).toHaveValue('19');
  });

  it('sends nothing when the finger scrolls the page', async () => {
    await show(heat(20));
    fireEvent.pointerDown(slider());
    move(25);
    fireEvent.pointerCancel(slider());
    letGo();
    await tick(200);
    expect(slider()).toHaveValue('20');
    expect(sent()).toHaveLength(0);
  });

  it('sends one command for a row of key presses', async () => {
    await show(heat(20));
    for (const value of [20.5, 21, 21.5]) {
      fireEvent.keyDown(slider(), { key: 'ArrowRight' });
      move(value);
      letGo();
      await tick(100);
    }
    await tick(KEY_REST_MS);
    expect(sent()).toMatchObject([{ value: 21.5 }]);
  });

  it('asks before it sends when it is guarded', async () => {
    await show(heat(20, { guard: 'confirm' }));
    fireEvent.pointerDown(slider());
    move(25);
    letGo();
    expect(sent()).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: /Really “25/ }));
    expect(sent()).toMatchObject([{ value: 25 }]);
  });
});

describe('a selection', () => {
  const mode = (options: PointControl['options'], patch: Partial<PointState> = {}, control: Partial<PointControl> = {}) => operable({ kind: 'select', options, ...control }, { value: 'day', ...patch });
  const few = [{ value: 'day', label: 'Day' }, { value: 'night', label: 'Night' }];

  it('shows the actual choice as pressed and marks the one that waits', async () => {
    await show(mode(few));
    fireEvent.click(screen.getByRole('button', { name: 'Night' }));
    expect(sent()).toMatchObject([{ value: 'night' }]);
    say('points', mode(few, { command: command({ value: 'night' }) }));
    await tick();
    expect(screen.getByRole('button', { name: 'Day' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('button', { name: 'Night' })).toHaveAttribute('data-wait');
    expect(note()).toHaveTextContent('Waiting for the device: Night');
    // The same again is no new command, another one is.
    fireEvent.click(screen.getByRole('button', { name: 'Night' }));
    expect(sent()).toHaveLength(1);
    fireEvent.click(screen.getByRole('button', { name: 'Day' }));
    expect(sent()).toHaveLength(2);
  });

  it('is a list for many options, with a guard that can be cancelled', async () => {
    const many = ['a', 'b', 'c', 'd', 'e'].map((value) => ({ value }));
    await show(mode(many, { value: 'a' }, { guard: 'hold' }));
    const list = screen.getByRole('combobox', { name: 'Lamp' });
    fireEvent.change(list, { target: { value: 'c' } });
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(list).toHaveValue('a');
    fireEvent.change(list, { target: { value: 'c' } });
    fireEvent.pointerDown(screen.getByRole('button', { name: 'Hold for “c”' }));
    await tick(HOLD_MS);
    expect(sent()).toMatchObject([{ value: 'c' }]);
  });
});
