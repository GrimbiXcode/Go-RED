import { describe, it, expect, vi, beforeEach } from 'vitest';
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react';
import type { NodeMetadata } from '../types/node';
import type { Flow, FlowNode } from '../types/flow';

const api = vi.hoisted(() => ({
  fetchContext: vi.fn(),
  deleteContextKey: vi.fn(),
  fetchSchedule: vi.fn(),
  searchNodes: vi.fn(),
  fetchConfigNodes: vi.fn(),
  fetchDeployed: vi.fn(),
  fetchLibrary: vi.fn(),
  fetchLibraryItem: vi.fn(),
  saveLibraryItem: vi.fn(),
  deleteLibraryItem: vi.fn(),
}));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

import { ContextPanel } from '../components/ContextPanel';
import { ConfigNodesPanel } from '../components/ConfigNodesPanel';
import { SearchDialog } from '../components/SearchDialog';
import { ChangesDialog } from '../components/ChangesDialog';
import { LibraryDialog } from '../components/LibraryDialog';
import { NodeEditTray } from '../components/NodeEditTray';
import { insertFromLibrary, saveSelectionToLibrary, saveTextToLibrary } from '../store/editorActions';
import { useContextStore } from '../store/contextStore';
import { useEditorStore } from '../store/editorStore';
import { useFlowStore } from '../store/flowStore';
import { useLibraryStore } from '../store/libraryStore';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { useRuntimeStore } from '../store/runtimeStore';
import { ApiError } from '../utils/api';

const node = (id: string, patch: Partial<FlowNode> = {}): FlowNode => ({ id, type: 'function', name: id, position: { x: 0, y: 0 }, config: {}, disabled: false, ...patch });
const flow = {
  id: 'f1',
  name: 'Main',
  description: '',
  status: 'running',
  nodes: { a: node('a', { config: { code: 'new' } }), b: node('b') },
  connections: [],
  config: { maxConcurrency: 0, environment: {} },
} as unknown as Flow;

const prop = (patch: object) => ({ type: 'string', description: '', enum: [], pattern: '', ...patch });
const injectType = {
  type: 'inject',
  name: 'Inject',
  category: 'input',
  inputs: [],
  outputs: [],
  configSchema: {
    properties: {
      repeat: prop({ label: 'Repeat', order: 1, widget: 'select', enum: ['none', 'time', 'cron'], default: 'none' }),
      at: prop({ label: 'At', order: 2, widget: 'time', visibleWhen: { property: 'repeat', values: ['time'] } }),
      days: prop({ label: 'On', order: 3, widget: 'weekdays', default: '*', visibleWhen: { property: 'repeat', values: ['time'] } }),
      crontab: prop({ label: 'Cron', order: 4, widget: 'text', visibleWhen: { property: 'repeat', values: ['cron'] } }),
      extra: prop({ type: 'object', label: 'Extra', order: 5, widget: 'json' }),
    },
  },
} as unknown as NodeMetadata;

beforeEach(() => {
  vi.clearAllMocks();
  vi.spyOn(window, 'confirm').mockReturnValue(true);
  useFlowStore.setState({ flow, subflow: null, selectedFlowId: 'f1', editVersion: 0, savedVersion: 0, saveState: 'idle', conflict: null });
  useEditorStore.setState({ selectedNodeIds: [], searchQuery: null, pendingReveal: null });
  useContextStore.setState({ contexts: {} });
  useLibraryStore.setState({ entries: {} });
  useNodeTypesStore.setState({ nodeTypes: [injectType] });
});

describe('ContextPanel', () => {
  it('shows flow, global and the selected node, and deletes a key', async () => {
    api.fetchContext.mockImplementation(async (path: string) => {
      if (path === '/node/a') throw new ApiError('not found', 404);
      return path === '/global' ? { memory: { count: { msg: '7', format: 'number' } } } : { memory: {} };
    });
    api.deleteContextKey.mockResolvedValue(undefined);
    useEditorStore.setState({ selectedNodeIds: ['a'] });
    render(<ContextPanel />);
    expect(await screen.findByText('count')).toBeInTheDocument();
    expect(screen.getByText('7')).toBeInTheDocument();
    await waitFor(() => expect(screen.getAllByText('No values')).toHaveLength(2));

    fireEvent.click(screen.getByRole('button', { name: 'Delete count' }));
    await waitFor(() => expect(api.deleteContextKey).toHaveBeenCalledWith('/global', 'memory', 'count'));
    expect(api.fetchContext.mock.calls.filter(([path]) => path === '/global')).toHaveLength(2);
  });
});

describe('inject schedule', () => {
  const save = vi.fn();
  const open = (config: Record<string, unknown>) => render(<NodeEditTray node={node('i', { type: 'inject', config })} onClose={vi.fn()} onSave={save} />);

  it('previews the next times as the server wrote them and edits weekdays as checkboxes', async () => {
    api.fetchSchedule.mockResolvedValue({ cron: '30 7 * * 1-5', next: ['2026-03-02T07:30:00+09:00'], zone: 'JST' });
    open({ repeat: 'time', at: '7:30', days: '1-5' });
    expect(screen.getByLabelText('At')).toHaveValue('07:30');
    expect(screen.getByLabelText('Sat')).not.toBeChecked();
    const preview = await screen.findByTestId('schedule-preview');
    expect(preview).toHaveTextContent('JST');
    expect(preview).toHaveTextContent('07:30:00');

    fireEvent.click(screen.getByLabelText('Sat'));
    for (const day of ['Mon', 'Tue', 'Wed', 'Thu', 'Fri']) fireEvent.click(screen.getByLabelText(day));
    fireEvent.click(screen.getByLabelText('Sat'));
    expect(screen.getByTestId('config-done')).toBeDisabled();
    fireEvent.click(screen.getByLabelText('Sun'));
    expect(screen.getByTestId('config-done')).toBeEnabled();
    fireEvent.click(screen.getByTestId('config-done'));
    expect(save.mock.calls[0][0].config.days).toBe('0');
  });

  it('blocks Done for a cron expression the server refuses', async () => {
    api.fetchSchedule.mockResolvedValue({ cron: '', next: [], zone: 'UTC', error: 'minute 61 is out of range' });
    open({ repeat: 'cron', crontab: '61 * * * *' });
    expect(await screen.findByTestId('schedule-error')).toHaveTextContent('minute 61');
    expect(screen.getByTestId('config-done')).toBeDisabled();
    api.fetchSchedule.mockResolvedValue({ cron: '1 * * * *', next: [], zone: 'UTC' });
    fireEvent.change(screen.getByLabelText('Cron'), { target: { value: '1 * * * *' } });
    await waitFor(() => expect(screen.getByTestId('config-done')).toBeEnabled());
  });
});

describe('SearchDialog', () => {
  it('searches while typing and picks with the keyboard', async () => {
    const container = { kind: 'subflow', id: 's1', name: 'Lib' };
    api.searchNodes.mockResolvedValue({ hits: [{ container: { kind: 'flow', id: 'f1', name: 'Main' }, nodeId: 'a', type: 'function', name: 'First' }, { container, nodeId: 'x', type: 'function', name: 'Second', property: 'code', value: 'return needle' }], more: false });
    const onPick = vi.fn();
    render(<SearchDialog initialQuery="" onClose={vi.fn()} onPick={onPick} />);
    const input = screen.getByTestId('search-input');
    fireEvent.change(input, { target: { value: 'needle' } });
    expect(await screen.findAllByTestId('search-hit')).toHaveLength(2);
    expect(screen.getByText('Subflow Lib')).toBeInTheDocument();
    fireEvent.keyDown(input, { key: 'ArrowDown' });
    fireEvent.keyDown(input, { key: 'Enter' });
    expect(onPick).toHaveBeenCalledWith(container, 'x');
  });
});

describe('ConfigNodesPanel', () => {
  it('lists usage, searches the users of a node and deletes unused ones of the open flow only', async () => {
    const own = { kind: 'flow', id: 'f1', name: 'Main' };
    api.fetchConfigNodes.mockResolvedValue([
      { container: own, nodeId: 'a', type: 'tls-config', name: 'Used', usedBy: ['b'] },
      { container: own, nodeId: 'b', type: 'tls-config', name: 'Idle', usedBy: [] },
      { container: { kind: 'flow', id: 'f2', name: 'Other' }, nodeId: 'c', type: 'tls-config', name: 'Elsewhere', usedBy: [] },
    ]);
    const removeNodes = vi.fn();
    useFlowStore.setState({ removeNodes });
    const onOpen = vi.fn();
    render(<ConfigNodesPanel onOpen={onOpen} />);
    fireEvent.click(await screen.findByText('1 node'));
    expect(useEditorStore.getState().searchQuery).toBe('uses:a');
    fireEvent.click(screen.getByText('Elsewhere'));
    expect(onOpen).toHaveBeenCalledWith({ kind: 'flow', id: 'f2', name: 'Other' }, 'c');
    expect(screen.queryByRole('button', { name: 'Delete Elsewhere' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Delete Idle' }));
    expect(removeNodes).toHaveBeenCalledWith(['b']);
    fireEvent.click(screen.getByLabelText('Unused only'));
    expect(screen.queryByText('Used')).not.toBeInTheDocument();
  });

  it('shows the status of running nodes, live for the open flow', async () => {
    const ending = { fill: 'red', text: 'certificate expired on 2026-01-01' };
    api.fetchConfigNodes.mockResolvedValue([
      { container: { kind: 'flow', id: 'f1', name: 'Main' }, nodeId: 'a', type: 'tls-config', name: 'Here', usedBy: [], status: { fill: 'green', text: 'stale' } },
      { container: { kind: 'shared', id: '_shared', name: '' }, nodeId: 'c', type: 'tls-config', name: 'Everywhere', usedBy: [], status: ending },
    ]);
    useRuntimeStore.setState({ nodeStatus: { f1: { a: { fill: 'yellow', text: 'certificate expires on 2026-02-01' } } } });
    render(<ConfigNodesPanel onOpen={vi.fn()} />);
    const shown = (await screen.findAllByTestId('config-node-status')).map((row) => row.textContent);
    expect(shown.sort()).toEqual(['certificate expired on 2026-01-01', 'certificate expires on 2026-02-01']);
    act(() => useRuntimeStore.setState({ nodeStatus: {} }));
    expect(screen.getAllByTestId('config-node-status')).toHaveLength(1);
  });
});

describe('ChangesDialog', () => {
  const props = { flow, canDeploy: true, onDeploy: vi.fn(), onClose: vi.fn(), onPick: vi.fn() };

  it('lists what a deploy would change', async () => {
    api.fetchDeployed.mockResolvedValue({ flow: { ...flow, nodes: { a: node('a', { config: { code: 'old' } }) } }, changedSecrets: {}, changedSubflows: [{ kind: 'subflow', id: 's', name: 'Lib' }] });
    render(<ChangesDialog {...props} />);
    const rows = await screen.findAllByTestId('diff-node');
    expect(rows.map((row) => row.dataset.kind)).toEqual(['added', 'changed']);
    expect(rows[1]).toHaveTextContent('old → new');
    expect(screen.getByText(/Lib/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Deploy' }));
    expect(props.onDeploy).toHaveBeenCalled();
  });

  it('lists everything as added when the flow does not run', async () => {
    api.fetchDeployed.mockRejectedValue(new ApiError('not deployed', 409));
    render(<ChangesDialog {...props} />);
    expect((await screen.findAllByTestId('diff-node')).map((row) => row.dataset.kind)).toEqual(['added', 'added']);
  });
});

describe('library', () => {
  it('saves the selection under a name, asking before it replaces', async () => {
    vi.spyOn(window, 'prompt').mockReturnValue(' tools/one ');
    api.fetchLibrary.mockResolvedValue([{ path: 'tools/one', updatedAt: '' }]);
    useEditorStore.setState({ selectedNodeIds: ['a'] });
    vi.mocked(window.confirm).mockReturnValueOnce(false);
    expect(await saveSelectionToLibrary()).toBe(false);
    expect(api.saveLibraryItem).not.toHaveBeenCalled();
    expect(await saveSelectionToLibrary()).toBe(true);
    expect(api.saveLibraryItem).toHaveBeenCalledWith('flows', 'tools/one', { nodes: [flow.nodes.a], connections: [] });
  });

  it('inserts copies with new ids and shows them', async () => {
    api.fetchLibraryItem.mockResolvedValue({ nodes: [node('a')] });
    const [id] = await insertFromLibrary('x');
    expect(id).not.toBe('a');
    expect(useFlowStore.getState().flow!.nodes[id]).toBeDefined();
    expect(useEditorStore.getState().pendingReveal).toEqual({ containerId: 'f1', nodeIds: [id] });
  });

  it('filters, picks and deletes entries', async () => {
    api.fetchLibrary.mockResolvedValue([{ path: 'x/one', updatedAt: '' }, { path: 'two', updatedAt: '' }]);
    const onPick = vi.fn(async () => {});
    const onClose = vi.fn();
    render(<LibraryDialog kind="functions" onClose={onClose} onPick={onPick} />);
    expect(await screen.findAllByTestId('library-entry')).toHaveLength(2);
    fireEvent.change(screen.getByLabelText('Filter'), { target: { value: 'ONE' } });
    fireEvent.click(screen.getByRole('button', { name: 'Delete x/one' }));
    await waitFor(() => expect(api.deleteLibraryItem).toHaveBeenCalledWith('functions', 'x/one'));
    fireEvent.click(screen.getByTestId('library-entry'));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(onPick).toHaveBeenCalledWith('x/one');
  });

  it('uses examples, but does not delete them, and saves over them without asking', async () => {
    api.fetchLibrary.mockResolvedValue([{ path: 'own', updatedAt: '' }, { path: 'Examples/SAP/Orders', example: true }]);
    const onPick = vi.fn(async () => {});
    render(<LibraryDialog kind="flows" onClose={vi.fn()} onPick={onPick} />);
    const entries = await screen.findAllByTestId('library-entry');
    expect(screen.getAllByRole('button', { name: /^Delete/ })).toHaveLength(1);
    fireEvent.click(entries[1]);
    await waitFor(() => expect(onPick).toHaveBeenCalledWith('Examples/SAP/Orders'));

    vi.spyOn(window, 'prompt').mockReturnValue('Examples/SAP/Orders');
    const confirm = vi.spyOn(window, 'confirm').mockClear();
    expect(await saveTextToLibrary('flows', 'x')).toBe(true);
    expect(confirm).not.toHaveBeenCalled();
  });
});
