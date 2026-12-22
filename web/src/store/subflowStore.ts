import { create } from 'zustand';
import type { Subflow } from '../types/generated';
import * as api from '../utils/api';
import { errorMessage } from '../utils/errors';

/**
 * The subflow definitions (`GET /api/subflows`, kept current by the
 * `subflow:list` broadcast). Creating and deleting go through REST here;
 * editing an open subflow is a working copy in `flowStore` like a flow, and
 * every save it makes lands here through `applySubflow`. The node type
 * catalogue (`nodeTypesStore`) derives one node type per subflow from this
 * list.
 */
interface SubflowState {
  subflows: Subflow[];
  loading: boolean;
  error: string | null;
  loadSubflows: () => Promise<void>;
  /** Creates a subflow (an empty one with one input and output unless `body` says otherwise). */
  createSubflow: (body: Partial<Subflow> & { name: string }) => Promise<Subflow>;
  deleteSubflow: (id: string) => Promise<void>;
  /** The names of the flows and subflows that place a subflow; while there are any, the server keeps it. */
  usersOf: (id: string) => Promise<string[]>;
  applySubflows: (subflows: Subflow[]) => void;
  applySubflow: (subflow: Subflow) => void;
}

const byName = (a: Subflow, b: Subflow) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id);

export const useSubflowStore = create<SubflowState>((set) => ({
  subflows: [],
  loading: false,
  error: null,

  loadSubflows: async () => {
    set({ loading: true, error: null });
    try {
      const subflows = await api.fetchSubflows();
      set({ subflows: [...subflows].sort(byName), loading: false });
    } catch (error) {
      set({ loading: false, error: errorMessage(error) });
    }
  },

  createSubflow: async (body) => {
    const created = await api.createSubflow(body);
    set((state) => ({ subflows: [...state.subflows.filter((s) => s.id !== created.id), created].sort(byName) }));
    return created;
  },

  deleteSubflow: async (id) => {
    await api.deleteSubflow(id);
    set((state) => ({ subflows: state.subflows.filter((s) => s.id !== id) }));
  },

  usersOf: async (id) => {
    const type = `subflow:${id}`;
    const { hits } = await api.searchNodes(`type:${type}`);
    const users = hits.filter((hit) => hit.type === type).map((hit) => [`${hit.container.kind}/${hit.container.id}`, hit.container.name] as const);
    return [...new Map(users).values()];
  },

  applySubflows: (subflows) => set({ subflows: [...subflows].sort(byName) }),

  applySubflow: (subflow) =>
    set((state) => ({ subflows: [...state.subflows.filter((s) => s.id !== subflow.id), subflow].sort(byName) })),
}));
