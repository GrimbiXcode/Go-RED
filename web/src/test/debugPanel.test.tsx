import { describe, it, expect, beforeEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import { DebugPanel, formatPayload, filterDebug, payloadTypeLabel } from '../components/DebugPanel';
import { dumpRows, isBufferView } from '../components/HexDump';
import { JsonTree } from '../components/JsonTree';
import { useRuntimeStore } from '../store/runtimeStore';
import { useFlowStore } from '../store/flowStore';
import type { DebugMessage } from '../types/generated';

function message(id: string, overrides: Partial<DebugMessage> = {}): DebugMessage {
  return { id, flowId: 'f', nodeId: 'n3', nodeName: 'Out', nodeType: 'debug', level: 'debug', payload: { count: 1 }, timestamp: '2026-09-19T10:00:00Z', ...overrides };
}

describe('formatPayload', () => {
  it('shows primitives as text and everything else as pretty JSON', () => {
    expect(formatPayload('tick')).toEqual({ text: 'tick', kind: 'string' });
    expect(formatPayload(42)).toEqual({ text: '42', kind: 'number' });
    expect(formatPayload(true)).toEqual({ text: 'true', kind: 'boolean' });
    expect(formatPayload(null)).toEqual({ text: 'null', kind: 'null' });
    expect(formatPayload(undefined).kind).toBe('null');
    expect(formatPayload({ a: 1 })).toEqual({ text: '{\n  "a": 1\n}', kind: 'json' });
  });
});

describe('buffers', () => {
  const view = { type: 'Buffer', length: 5000, base64: btoa('Temp\xff\x00: 21') };

  it('are named and searched as bytes', () => {
    expect(payloadTypeLabel(view)).toBe('Buffer(5000)');
    expect(formatPayload(view)).toEqual({ text: '54 65 6d 70 ff 00 3a 20 32 31', kind: 'buffer' });
    expect(filterDebug([message('1', { payload: view }), message('2')], 'FF 00').map((m) => m.id)).toEqual(['1']);
    expect(isBufferView({ ...view, unit: 'C' })).toBe(false);
    expect(isBufferView({ type: 'Buffer', length: 1 })).toBe(false);
  });

  it('are shown as offset, hexadecimal and ASCII', () => {
    expect(dumpRows(Uint8Array.from([0x54, 0x65, 0x6d, 0x70, 0xff, 0, 0x3a, 0x20, 0x32]))).toEqual([
      { offset: '0000', hex: '54 65 6d 70 ff 00 3a 20', text: 'Temp..: ' },
      { offset: '0008', hex: '32'.padEnd(23), text: '2' },
    ]);
  });

  it('open inside of an object, and tell how much is missing', () => {
    render(<JsonTree value={{ raw: view, n: 1 }} />);
    expect(screen.queryByTestId('hex-dump')).not.toBeInTheDocument();
    fireEvent.click(screen.getByText('Buffer(5000)'));
    expect(screen.getByTestId('hex-dump')).toHaveTextContent('Temp..:');
    expect(screen.getByTestId('hex-dump')).toHaveTextContent('… 4990 more bytes');
  });
});

describe('filterDebug', () => {
  const entries = [
    message('1', { nodeName: 'Out', topic: 'sensors/temp', payload: { value: 21 } }),
    message('2', { nodeName: 'Errors', nodeId: 'fn', level: 'error', payload: 'boom' }),
  ];

  it('matches node name, node id, topic and payload text, case-insensitively', () => {
    expect(filterDebug(entries, '')).toBe(entries);
    expect(filterDebug(entries, 'TEMP').map((m) => m.id)).toEqual(['1']);
    expect(filterDebug(entries, 'fn').map((m) => m.id)).toEqual(['2']);
    expect(filterDebug(entries, 'boom').map((m) => m.id)).toEqual(['2']);
    expect(filterDebug(entries, '"value": 21').map((m) => m.id)).toEqual(['1']);
    expect(filterDebug(entries, 'nothing')).toEqual([]);
  });
});

describe('DebugPanel', () => {
  beforeEach(() => {
    useRuntimeStore.setState({ nodeStatus: {}, metrics: {}, debug: {}, subscribed: {} });
    useFlowStore.setState({ flow: null });
  });

  it('stays empty when no flow is open', () => {
    render(<DebugPanel />);
    expect(screen.queryByText('No messages')).not.toBeInTheDocument();
    expect(screen.queryByTestId('debug-live')).not.toBeInTheDocument();
  });

  it('shows that there are no messages, the live indicator and the entry count', () => {
    render(<DebugPanel flowId="f" />);
    expect(screen.getByText('No messages')).toBeInTheDocument();
    expect(screen.getByTestId('debug-live')).toHaveAttribute('data-live', 'false');
    expect(screen.getByTestId('debug-summary')).toHaveTextContent('0 entries');

    act(() => useRuntimeStore.getState().setSubscribed('f', true));
    expect(screen.getByTestId('debug-live')).toHaveAttribute('data-live', 'true');
  });

  it('renders live entries with node label, topic, level and payload', () => {
    render(<DebugPanel flowId="f" />);
    act(() => {
      useRuntimeStore.getState().applyDebugMessage(message('1', { topic: 'sensors/temp', payload: 'warm' }));
      useRuntimeStore.getState().applyDebugMessage(message('2', { nodeName: undefined, nodeType: undefined, nodeId: 'fn', level: 'error', payload: 'boom' }));
    });

    const entries = screen.getAllByTestId('debug-message');
    expect(entries).toHaveLength(2);
    expect(entries[0]).toHaveAttribute('data-level', 'debug');
    expect(entries[0]).toHaveTextContent('Out');
    expect(entries[0]).toHaveTextContent('sensors/temp');
    expect(entries[0]).toHaveTextContent('warm');
    expect(entries[1]).toHaveAttribute('data-level', 'error');
    expect(entries[1]).toHaveTextContent('error');
    expect(entries[1]).toHaveTextContent('fn');
    expect(screen.getByTestId('debug-summary')).toHaveTextContent('2 entries');
  });

  it('falls back to the flow definition for the node label', () => {
    useFlowStore.setState({
      flow: {
        id: 'f',
        name: 'F',
        description: '',
        nodes: { fn: { id: 'fn', type: 'function', name: 'Transform', position: { x: 0, y: 0 }, config: {}, disabled: false } },
        connections: [],
        status: 'running',
        config: { maxConcurrency: 1, environment: {} },
        createdAt: '',
        updatedAt: '',
      },
    });
    render(<DebugPanel flowId="f" />);
    act(() => useRuntimeStore.getState().applyDebugMessage(message('1', { nodeName: undefined, nodeType: undefined, nodeId: 'fn', level: 'error', payload: 'boom' })));
    expect(screen.getByTestId('debug-message')).toHaveTextContent('Transform');
  });

  it('filters entries and clears them', () => {
    useRuntimeStore.getState().applyDebugMessage(message('1', { payload: 'alpha' }));
    useRuntimeStore.getState().applyDebugMessage(message('2', { payload: 'beta' }));
    render(<DebugPanel flowId="f" />);
    expect(screen.getAllByTestId('debug-message')).toHaveLength(2);

    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'beta' } });
    expect(screen.getAllByTestId('debug-message')).toHaveLength(1);
    expect(screen.getByTestId('debug-summary')).toHaveTextContent('1 entry of 2');

    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'zzz' } });
    expect(screen.getByText('No entries match the filter')).toBeInTheDocument();

    fireEvent.change(screen.getByRole('searchbox'), { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    expect(screen.queryAllByTestId('debug-message')).toHaveLength(0);
    expect(screen.getByText('No messages')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Clear' })).toBeDisabled();
  });
});
