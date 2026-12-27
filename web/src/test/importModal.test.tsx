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
    expect(screen.getByText(/Please select a JSON or YAML file/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Import' })).toBeDisabled();
  });

  it('shows what an OpenAPI file has', async () => {
    render(<ImportModal isOpen onClose={() => {}} onFlowImported={() => {}} />);
    const choose = (text: string, name: string) => fireEvent.change(screen.getByLabelText('Flow file'), { target: { files: [new File([text], name)] } });
    choose('openapi: 3.0.3\ninfo:\n  title: "Orders"\npaths:\n  /a:\n    get:\n      x: 1\n    post:\n  /b:\n    put:\ncomponents:\n  get:\n', 'api.yaml');
    const yaml = await screen.findByTestId('import-preview');
    expect(yaml).toHaveTextContent('Name: Orders');
    expect(yaml).toHaveTextContent('Endpoints: 3');
    choose(JSON.stringify({ openapi: '3.1.0', info: { title: 'Stock' }, paths: { '/a': { get: {}, parameters: [] } } }), 'api.json');
    await waitFor(() => expect(screen.getByTestId('import-preview')).toHaveTextContent('Endpoints: 1'));
    expect(screen.getByTestId('import-preview')).toHaveAttribute('data-format', 'openapi');
    choose('a: b', 'other.yml');
    expect(await screen.findByText(/nor an OpenAPI description/)).toBeInTheDocument();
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
  it('sends YAML as a text and says what was added for all flows', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ format: 'openapi', flowId: 'f', name: 'x', shared: { created: ['c'], kept: [] } }), { status: 201 }));
    vi.stubGlobal('fetch', fetchMock);
    try {
      const result = await apiImportFlow({ text: async () => 'openapi: 3.0.0' } as unknown as File);
      const [, options] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
      expect(JSON.parse(String(options.body))).toBe('openapi: 3.0.0');
      expect(result.shared?.created).toEqual(['c']);
    } finally {
      vi.unstubAllGlobals();
    }
  });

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
