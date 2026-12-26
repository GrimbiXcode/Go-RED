import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';

const api = vi.hoisted(() => ({ fetchParameters: vi.fn(), saveParameters: vi.fn(), applyParameters: vi.fn(), fetchSecretNames: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { ParametersDialog } from '../components/ParametersDialog';
import { useAccessStore } from '../lib/access';
import { ApiError } from '../utils/api';
import type { ParametersResponse } from '../types/generated';

const line = { kind: 'flow', id: 'f', name: 'Line 1' };
const response = (patch: Partial<ParametersResponse> = {}): ParametersResponse => ({
  revision: 3,
  parameters: [
    { name: 'HOST', kind: 'text', value: '10.0.0.7', description: 'The press' },
    { name: 'PASS', kind: 'secret', value: '__PWRD__' },
  ],
  uses: [{ name: 'HOST', usedIn: [{ container: line, nodes: 1 }] }],
  missing: [],
  outdated: [],
  ...patch,
});
const saveButton = () => screen.getByRole('button', { name: 'Save' });
const value = (name: string) => screen.getByLabelText(`Value of ${name}`, { selector: 'input' });

beforeEach(() => {
  api.fetchParameters.mockReset().mockResolvedValue(response());
  api.saveParameters.mockReset().mockResolvedValue(response({ revision: 4 }));
  api.applyParameters.mockReset();
  api.fetchSecretNames.mockReset().mockResolvedValue([]);
});
afterEach(() => useAccessStore.setState({ access: null }));

describe('ParametersDialog', () => {
  it('changes, adds and keeps parameters', async () => {
    api.fetchParameters.mockResolvedValue(response({ missing: [{ name: 'PORT', usedIn: [{ container: line, nodes: 1 }] }] }));
    render(<ParametersDialog onClose={() => undefined} />);
    expect(await screen.findByText('Used in: Line 1')).toBeInTheDocument();
    expect(screen.getByText('Not used')).toBeInTheDocument();
    expect(value('PASS')).toHaveValue('');
    expect(saveButton()).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Set PORT' }));
    expect(screen.queryByTestId('parameters-missing')).toBeNull();
    fireEvent.change(screen.getByLabelText('Kind of PORT'), { target: { value: 'number' } });
    fireEvent.click(saveButton());
    expect(screen.getByText("Must be a number")).toBeInTheDocument();
    expect(api.saveParameters).not.toHaveBeenCalled();
    fireEvent.change(value('PORT'), { target: { value: '1502' } });
    fireEvent.click(saveButton());
    await waitFor(() =>
      expect(api.saveParameters).toHaveBeenCalledWith({
        revision: 3,
        parameters: [
          { name: 'HOST', kind: 'text', value: '10.0.0.7', description: 'The press' },
          { name: 'PASS', kind: 'secret', value: '__PWRD__' },
          { name: 'PORT', kind: 'number', value: 1502 },
        ],
      })
    );
  });

  it('refuses names that cannot work and a secret under a new name', async () => {
    render(<ParametersDialog onClose={() => undefined} />);
    const names = await screen.findAllByLabelText('Name');
    for (const [index, name, text] of [
      [0, '1st', /Use letters/],
      [0, 'GR_X', /reserved/],
      [0, 'PASS', /exists already/],
      [1, 'PASS2', /Enter the secret again/],
    ] as [number, string, RegExp][]) {
      fireEvent.change(names[0], { target: { value: 'HOST' } });
      fireEvent.change(names[index], { target: { value: name } });
      expect(screen.getAllByText(text).length).toBeGreaterThan(0);
    }
    fireEvent.click(saveButton());
    expect(api.saveParameters).not.toHaveBeenCalled();
  });

  it('says that somebody else saved, and reloads', async () => {
    api.saveParameters.mockRejectedValue(new ApiError('changed', 409));
    render(<ParametersDialog onClose={() => undefined} />);
    await screen.findByText('Not used');
    fireEvent.change(value('HOST'), { target: { value: 'x' } });
    fireEvent.click(saveButton());
    const alert = await screen.findByRole('alert');
    expect(value('HOST')).toHaveValue('x');
    fireEvent.click(within(alert).getByRole('button', { name: 'Reload' }));
    await waitFor(() => expect(value('HOST')).toHaveValue('10.0.0.7'));
  });

  it('restarts what runs with old values and names what could not', async () => {
    api.fetchParameters.mockResolvedValue(response({ outdated: [line] }));
    api.applyParameters.mockResolvedValue({ mode: 'parameters', results: [{ flowId: 'f', status: 'running', message: 'port in use' }] });
    render(<ParametersDialog onClose={() => undefined} />);
    expect(await screen.findByTestId('parameters-outdated')).toHaveTextContent('Line 1');
    fireEvent.click(screen.getByRole('button', { name: 'Restart them' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Line 1: port in use');
  });

  it('only shows them to who may not edit', async () => {
    useAccessStore.setState({ access: { edit: false } as never });
    render(<ParametersDialog onClose={() => undefined} />);
    await screen.findByText('Not used');
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull();
    expect(screen.queryByText('Add a parameter')).toBeNull();
    expect(value('HOST')).toBeDisabled();
  });
});
