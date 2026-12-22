import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { NodeProps } from '@xyflow/react';
import type { CanvasNode } from '../components/canvasTypes';
import type { Flow } from '../types/flow';

const ws = vi.hoisted(() => ({ connected: true, send: vi.fn() }));
vi.mock('../lib/wsClient', () => ({ wsClient: { getState: () => ({ connected: ws.connected }), send: ws.send } }));
vi.mock('../components/NodeHandles', () => ({ NodeHandles: () => null }));

import { InjectNode } from '../components/InjectNode';
import { useFlowStore } from '../store/flowStore';
import { useNotificationStore } from '../store/notificationStore';
import type { Subflow } from '../types/generated';

const node = { id: 'i', type: 'inject', name: '', position: { x: 0, y: 0 }, config: {}, disabled: false };
const open = (status: string) => useFlowStore.setState({ flow: { id: 'f', name: 'F', status, nodes: { i: node }, connections: [] } as unknown as Flow, subflow: null });
const toasts = () => useNotificationStore.getState().toasts;
const draw = () => {
  render(<InjectNode {...({ id: 'i', data: { label: 'Inject', node, metadata: null, outputs: [], flowId: 'f' } } as unknown as NodeProps<CanvasNode>)} />);
  return screen.getByRole('button', { name: 'Inject a message now' });
};

beforeEach(() => {
  ws.connected = true;
  ws.send.mockReset().mockResolvedValue(undefined);
  useNotificationStore.setState({ toasts: [] });
});

describe('InjectNode', () => {
  it('sends to a running flow', async () => {
    open('running');
    fireEvent.click(draw());
    await waitFor(() => expect(ws.send).toHaveBeenCalledWith('message:send', expect.objectContaining({ flowId: 'f', nodeId: 'i' })));
    expect(toasts()).toHaveLength(0);
  });

  it('says so when the server is not reachable, and sends nothing later', () => {
    open('running');
    ws.connected = false;
    fireEvent.click(draw());
    expect(ws.send).not.toHaveBeenCalled();
    expect(toasts()[0]).toMatchObject({ type: 'error', message: 'The server cannot be reached' });
  });

  it('offers a deploy when the flow is stopped', () => {
    open('draft');
    fireEvent.click(draw());
    expect(ws.send).not.toHaveBeenCalled();
    expect(toasts()[0]).toMatchObject({ message: 'Flow is not running', links: [{ label: 'Deploy' }] });
  });

  it('is off inside a subflow', () => {
    open('draft');
    useFlowStore.setState({ subflow: { id: 'f' } as Subflow });
    expect(draw()).toBeDisabled();
  });
});
