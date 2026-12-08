import { create } from 'zustand';
import type { NodeMetadata } from '../types/node';
import * as api from '../utils/api';
import { errorMessage } from '../utils/errors';
import { mergeNodeTypes } from '../lib/subflows';
import { useSubflowStore } from './subflowStore';

/**
 * The catalogue of node types: palette, canvas, edit tray, sidebar and
 * import preview read `nodeTypes`. It is the server's types
 * (`GET /api/nodes`, read-only) plus what the editor derives: the input
 * and output nodes of a subflow working copy and one type per subflow
 * (`subflow:<id>`, from `subflowStore`), so instances behave like any
 * other node.
 */
interface NodeTypesState {
  /** Everything the editor knows; what components read. */
  nodeTypes: NodeMetadata[];
  /** The server's node types alone. */
  serverTypes: NodeMetadata[];
  loading: boolean;
  error: string | null;
  loadNodeTypes: () => Promise<void>;
}

export const useNodeTypesStore = create<NodeTypesState>((set) => ({
  nodeTypes: mergeNodeTypes([], []),
  serverTypes: [],
  loading: false,
  error: null,

  loadNodeTypes: async () => {
    set({ loading: true, error: null });
    try {
      const serverTypes = await api.getNodes();
      set({ serverTypes, nodeTypes: mergeNodeTypes(serverTypes, useSubflowStore.getState().subflows), loading: false });
    } catch (error) {
      set({ loading: false, error: errorMessage(error) });
    }
  },
}));

// Every change of the subflow list changes the subflow node types.
useSubflowStore.subscribe((state, previous) => {
  if (state.subflows === previous.subflows) return;
  useNodeTypesStore.setState((current) => ({ nodeTypes: mergeNodeTypes(current.serverTypes, state.subflows) }));
});
