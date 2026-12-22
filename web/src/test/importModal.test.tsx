import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { ImportModal } from '../components/ImportModal';
import { useFlowStore } from '../store/flowStore';
import { useNotificationStore } from '../store/notificationStore';
import { importFlow as apiImportFlow } from '../utils/api';

const nodeRedExport = JSON.stringify([{ id: 't', type: 'tab', label: 'Tab' }]);

describe('ImportModal credentials', () => {
  const importFlow = vi.fn(async () => ({
    format: 'node-red' as const,
    flowId: 'f',
    name: 'Tab',
    flows: [{ flowId: 'f', originalId: 't', name: 'Tab' }],
    subflows: [],
    warnings: [],
    message: '',
  }));

  beforeEach(() => {
    importFlow.mockClear();
    useFlowStore.setState({ importFlow });
  });

  const chooseFlows = async () => {
    const flows = new File([nodeRedExport], 'flows.json', { type: 'application/json' });
    fireEvent.change(screen.getByLabelText('Flow file'), { target: { files: [flows] } });
    await screen.findByTestId('import-credentials');
    return flows;
  };

  it('sends flows_cred.json and the secret with a Node-RED export', async () => {
    render(<ImportModal isOpen onClose={() => {}} onFlowImported={() => {}} />);
    expect(screen.queryByTestId('import-credentials')).not.toBeInTheDocument();
    const flows = await chooseFlows();

    const creds = new File(['{"$":"00"}'], 'flows_cred.json', { type: 'application/json' });
    fireEvent.change(screen.getByLabelText('Credentials (flows_cred.json, optional)'), { target: { files: [creds] } });
    fireEvent.change(screen.getByLabelText('credentialSecret of the Node-RED installation'), { target: { value: 's3cret' } });
    fireEvent.click(screen.getByRole('button', { name: 'Import' }));

    await waitFor(() => expect(importFlow).toHaveBeenCalledWith(flows, { file: creds, secret: 's3cret' }));
  });

  it('can be tried again after the server refused it, and Escape keeps the chosen file', async () => {
    const onClose = vi.fn();
    render(<ImportModal isOpen onClose={onClose} onFlowImported={() => {}} />);
    await chooseFlows();
    importFlow.mockRejectedValueOnce(new Error('wrong secret'));
    fireEvent.click(screen.getByRole('button', { name: 'Import' }));
    expect(await screen.findByText('Error: wrong secret')).toBeInTheDocument();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Import' }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
  });

  it('closes on Escape while nothing is chosen, and refuses other files', () => {
    const onClose = vi.fn();
    render(<ImportModal isOpen onClose={onClose} onFlowImported={() => {}} />);
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    fireEvent.change(screen.getByLabelText('Flow file'), { target: { files: [new File(['x'], 'photo.png')] } });
    expect(screen.getByText(/Please select a JSON file/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Import' })).toBeDisabled();
  });

  it('imports without credentials when none are chosen', async () => {
    render(<ImportModal isOpen onClose={() => {}} onFlowImported={() => {}} />);
    const flows = await chooseFlows();
    fireEvent.click(screen.getByRole('button', { name: 'Import' }));
    await waitFor(() => expect(importFlow).toHaveBeenCalledWith(flows));
  });

  it('says which data points were kept', async () => {
    useNotificationStore.setState({ toasts: [] });
    const result = await importFlow();
    importFlow.mockResolvedValueOnce({ ...result, points: { created: ['a'], kept: ['room/temp'] } } as typeof result);
    render(<ImportModal isOpen onClose={() => {}} onFlowImported={() => {}} />);
    await chooseFlows();
    fireEvent.click(screen.getByRole('button', { name: 'Import' }));
    await waitFor(() => expect(useNotificationStore.getState().toasts.map((n) => n.message).join()).toContain('was not changed: room/temp'));
  });
});

describe('api.importFlow', () => {
  it('wraps a Node-RED export and its credentials in one body', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ format: 'node-red', flows: [], warnings: [] }), { status: 201 }));
    vi.stubGlobal('fetch', fetchMock);
    try {
      // jsdom's File has no text(); the API needs nothing else.
      const asFile = (content: string) => ({ text: async () => content }) as unknown as File;
      await apiImportFlow(asFile(nodeRedExport), { file: asFile('{"$":"00"}'), secret: 'k' });
      const [, options] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
      expect(JSON.parse(String(options.body))).toEqual({ flows: JSON.parse(nodeRedExport), credentials: { $: '00' }, credentialSecret: 'k' });
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
