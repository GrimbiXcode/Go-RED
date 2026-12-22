import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchPoint: vi.fn(), savePoint: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { NodeEditTray } from '../components/NodeEditTray';
import de from '../i18n/de';
import en from '../i18n/en';
import type { PointDefinition, PointKind, PointState } from '../types/generated';
import { ApiError } from '../utils/api';

const state = (kind: PointKind, definition: Partial<PointDefinition> = {}): PointState => ({
  path: 'a/b',
  name: 'b',
  kind,
  value: null,
  staleAfter: 0,
  level: 'normal',
  active: false,
  defined: true,
  definition: { path: 'a/b', kind: 'auto', limits: {}, ...definition },
});

/** Opens the tray of a node and waits for its point. */
async function open(type: 'point' | 'command', point: PointState | null) {
  if (point) api.fetchPoint.mockResolvedValue(point);
  else api.fetchPoint.mockRejectedValue(new ApiError('not found', 404));
  const onSave = vi.fn();
  render(<NodeEditTray node={{ id: 'n', type, name: '', position: { x: 0, y: 0 }, config: { path: 'a/b' }, disabled: false }} onClose={vi.fn()} onSave={onSave} />);
  await screen.findByTestId('point-settings');
  return onSave;
}
const control = () => screen.getByLabelText('Operation', { selector: 'select' }) as HTMLSelectElement;
const change = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
async function done(onSave: ReturnType<typeof vi.fn>): Promise<PointDefinition> {
  fireEvent.click(screen.getByTestId('config-done'));
  await waitFor(() => expect(onSave).toHaveBeenCalled());
  return api.savePoint.mock.calls[0]?.[0];
}

beforeEach(() => {
  api.fetchPoint.mockReset();
  api.savePoint.mockReset().mockResolvedValue({});
});

describe('operating a point', () => {
  it.each([
    [null, 'switch', 'boolean'],
    [state('auto'), 'switch', 'boolean'],
    [state('number'), 'slider', 'number'],
    [state('text'), 'button', 'auto'],
    [state('auto', { kind: 'text' }), 'button', 'text'],
  ] as const)('a command node suggests a control that fits (%#)', async (point, kind, pointKind) => {
    const onSave = await open('command', point);
    expect(control().value).toBe(kind);
    const saved = await done(onSave);
    expect(saved).toMatchObject({ path: 'a/b', kind: pointKind, control: { kind } });
    if (kind === 'slider') expect(saved.control).toMatchObject({ min: 0, max: 100, step: 1 });
  });

  it('a command node leaves a control that is there alone, and a point node suggests none', async () => {
    const onSave = await open('command', state('boolean', { kind: 'boolean', control: { kind: 'switch', guard: 'hold' } }));
    expect(control().value).toBe('switch');
    expect(await done(onSave)).toBeUndefined();
  });

  it('a point node suggests nothing', async () => {
    const onSave = await open('point', state('number'));
    expect(control().value).toBe('');
    expect(await done(onSave)).toBeUndefined();
  });

  it('offers what fits the control and sets the kind', async () => {
    const onSave = await open('point', state('auto'));
    fireEvent.change(control(), { target: { value: 'switch' } });
    expect(screen.queryByLabelText('Kind')).toBeNull();
    expect(screen.getByText('No running flow receives this.')).toBeInTheDocument();
    change('Protection against accidents', 'hold');
    fireEvent.change(control(), { target: { value: 'slider' } });
    expect(screen.getByLabelText('Protection against accidents')).toHaveValue('confirm');
    expect(screen.queryByRole('option', { name: 'Press and hold' })).toBeNull();
    change('Maximum', '30');
    change('Step', '0.5');
    change('Unit', '°C');
    change('Time for the confirmation (seconds)', '20');
    expect(await done(onSave)).toEqual({ path: 'a/b', kind: 'number', unit: '°C', limits: {}, control: { kind: 'slider', min: 0, max: 30, step: 0.5, timeout: 20, guard: 'confirm' } });
  });

  it('edits the options of a selection', async () => {
    const onSave = await open('point', state('text'));
    fireEvent.change(control(), { target: { value: 'select' } });
    change('Value 1', 'day');
    fireEvent.click(screen.getByTestId('point-option-add'));
    change('Value 2', 'night');
    change('Label (optional) 2', 'Night');
    fireEvent.click(screen.getByTestId('point-option-add'));
    fireEvent.click(screen.getByRole('button', { name: 'Remove option 3' }));
    fireEvent.click(screen.getByLabelText('Wait for confirmation'));
    expect(screen.queryByLabelText('Time for the confirmation (seconds)')).toBeNull();
    expect(await done(onSave)).toMatchObject({ kind: 'text', control: { kind: 'select', noFeedback: true, options: [{ value: 'day' }, { value: 'night', label: 'Night' }] } });
  });

  it('can be taken away again', async () => {
    const onSave = await open('point', state('boolean', { kind: 'boolean', control: { kind: 'switch' } }));
    fireEvent.change(control(), { target: { value: '' } });
    const saved = await done(onSave);
    expect(saved.control).toBeUndefined();
    expect(saved.kind).toBe('boolean');
  });

  it('keeps edits while another tab is open', async () => {
    const onSave = await open('point', state('boolean'));
    fireEvent.change(control(), { target: { value: 'button' } });
    change('Text on the button', 'Open');
    fireEvent.click(screen.getByTestId('config-tab-help'));
    fireEvent.click(screen.getByTestId('config-tab-properties'));
    expect(await screen.findByLabelText('Text on the button')).toHaveValue('Open');
    expect(await done(onSave)).toMatchObject({ control: { kind: 'button', label: 'Open' } });
  });

  it('shows number settings of a button only when there are some', async () => {
    await open('point', state('auto', { control: { kind: 'button' } }));
    expect(screen.queryByLabelText('Unit')).toBeNull();
    fireEvent.change(control(), { target: { value: '' } });
    change('Unit', 'K');
    fireEvent.change(control(), { target: { value: 'button' } });
    expect(screen.getByLabelText('Unit')).toHaveValue('K');
  });

  it('Escape closes the tray with a mere suggestion, but not with a change', async () => {
    api.fetchPoint.mockResolvedValue(state('auto'));
    const onClose = vi.fn();
    render(<NodeEditTray node={{ id: 'n', type: 'command', name: '', position: { x: 0, y: 0 }, config: { path: 'a/b' }, disabled: false }} onClose={onClose} onSave={vi.fn()} />);
    await screen.findByTestId('point-settings');
    await waitFor(() => expect(control().value).toBe('switch'));
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    change('Name on the dashboard', 'Lamp');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('has the same strings in both languages', () => {
    const keys = (value: object, prefix = ''): string[] => Object.entries(value).flatMap(([key, child]) => (typeof child === 'object' ? keys(child, `${prefix}${key}.`) : [prefix + key]));
    expect(keys(de.point).sort()).toEqual(keys(en.point).sort());
  });
});
