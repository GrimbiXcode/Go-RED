import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { ConflictDialog } from '../components/ConflictDialog';
import { useFlowStore } from '../store/flowStore';

describe('ConflictDialog', () => {
  const resolveConflict = vi.fn(async () => {
    useFlowStore.setState({ conflict: false });
  });

  beforeEach(() => {
    resolveConflict.mockClear();
    useFlowStore.setState({ conflict: false, resolveConflict });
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
});
