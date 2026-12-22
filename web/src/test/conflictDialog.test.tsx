import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { ConflictDialog } from '../components/ConflictDialog';
import { useFlowStore } from '../store/flowStore';
import type { Flow } from '../types/flow';

const api = vi.hoisted(() => ({ fetchFlow: vi.fn() }));
vi.mock('../utils/api', async (original) => ({ ...(await original<typeof import('../utils/api')>()), ...api }));

const flow = (name: string) => ({ id: 'f', name, nodes: {}, connections: [], config: {} }) as unknown as Flow;

describe('ConflictDialog', () => {
  const resolveConflict = vi.fn(async () => {
    useFlowStore.setState({ conflict: false });
  });

  beforeEach(() => {
    resolveConflict.mockClear();
    api.fetchFlow.mockReset().mockResolvedValue(flow('Theirs'));
    useFlowStore.setState({ conflict: false, resolveConflict, flow: flow('Mine') });
  });

  it('stays hidden without a conflict', () => {
    render(<ConflictDialog />);
    expect(screen.queryByTestId('conflict-dialog')).not.toBeInTheDocument();
  });

  it('offers to reload or overwrite and closes once resolved', async () => {
    useFlowStore.setState({ conflict: true });
    render(<ConflictDialog />);
    expect(screen.getByRole('dialog', { name: 'The flow was changed elsewhere' })).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('conflict-overwrite'));
    expect(resolveConflict).toHaveBeenCalledWith('overwrite');
    await waitFor(() => expect(screen.queryByTestId('conflict-dialog')).not.toBeInTheDocument());
  });

  it('shows the differences at once, and Escape is no way out', async () => {
    useFlowStore.setState({ conflict: true });
    render(<ConflictDialog />);
    expect(await screen.findByTestId('flow-diff')).toHaveTextContent('Theirs → Mine');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('conflict-dialog')).toBeInTheDocument();
  });

  it('can be resolved when the differences do not load', async () => {
    api.fetchFlow.mockRejectedValue(new Error('no answer'));
    useFlowStore.setState({ conflict: true });
    render(<ConflictDialog />);
    expect(await screen.findByText('no answer')).toBeInTheDocument();
    expect(screen.getByTestId('conflict-reload')).toBeEnabled();
  });
});
