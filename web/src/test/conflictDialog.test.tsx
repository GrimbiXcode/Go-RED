import { describe, it, expect, vi, beforeEach } from 'vitest';
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react';
import { ConflictDialog } from '../components/ConflictDialog';
import { useFlowStore } from '../store/flowStore';
import type { ProjectConflict } from '../types/generated';

const item = (property: string, theirs = 'Theirs'): ProjectConflict => ({ key: `flows/f.json#/nodes/n/${property}`, kind: 'flow', id: 'f', name: 'Flow', itemKind: 'node', itemId: 'n', property, ours: 'Mine', theirs });

describe('ConflictDialog', () => {
  const resolveConflict = vi.fn(async () => {
    useFlowStore.setState({ conflict: null });
  });

  beforeEach(() => {
    resolveConflict.mockClear();
    useFlowStore.setState({ conflict: null, resolveConflict });
  });

  it('stays hidden without a conflict', () => {
    render(<ConflictDialog />);
    expect(screen.queryByTestId('conflict-dialog')).not.toBeInTheDocument();
  });

  it('saves once everything is decided; Escape is no way out', async () => {
    useFlowStore.setState({ conflict: { revision: 'r2', items: [item('name'), item('description')] } });
    render(<ConflictDialog />);
    fireEvent.keyDown(window, { key: 'Escape' });
    const save = screen.getByTestId('conflict-save');
    fireEvent.click(screen.getAllByTestId('conflict-theirs')[0].querySelector('input')!);
    expect(save).toBeDisabled();
    fireEvent.click(screen.getAllByTestId('conflict-ours')[1].querySelector('input')!);
    fireEvent.click(save);
    expect(resolveConflict).toHaveBeenCalledWith({
      [item('name').key]: { use: 'theirs', value: undefined },
      [item('description').key]: { use: 'ours', value: undefined },
    });
    await waitFor(() => expect(screen.queryByTestId('conflict-dialog')).not.toBeInTheDocument());
  });

  it('keeps only decisions about what is still the same', () => {
    useFlowStore.setState({ conflict: { revision: 'r2', items: [item('name'), item('description')] } });
    render(<ConflictDialog />);
    fireEvent.click(screen.getByTestId('conflict-all-mine'));
    expect(screen.getByTestId('conflict-save')).toBeEnabled();
    act(() => useFlowStore.setState({ conflict: { revision: 'r3', items: [item('name'), item('description', 'Newer')] } }));
    const chosen = screen.getAllByTestId('conflict-ours').map((option) => option.querySelector('input')!.checked);
    expect(chosen).toEqual([true, false]);
  });
});
