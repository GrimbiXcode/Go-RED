import { create } from 'zustand';
import type { NodeMetadata } from '../types/node';
import * as api from '../utils/api';
import { errorMessage } from '../utils/errors';

/**
 * The read-only catalogue of node types (`GET /api/nodes`): palette,
 * canvas, edit tray, sidebar and import preview read it; nothing edits it.
 */
interface NodeTypesState {
  nodeTypes: NodeMetadata[];
  loading: boolean;
  error: string | null;
  loadNodeTypes: () => Promise<void>;
}

export const useNodeTypesStore = create<NodeTypesState>((set) => ({
  nodeTypes: [],
  loading: false,
  error: null,

  loadNodeTypes: async () => {
    set({ loading: true, error: null });
    try {
      const nodeTypes = await api.getNodes();
      set({ nodeTypes, loading: false });
    } catch (error) {
      set({ loading: false, error: errorMessage(error) });
    }
  },
}));
