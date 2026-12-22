import { create } from 'zustand';
import * as api from '../utils/api';
import { errorMessage } from '../utils/errors';

export interface ContextEntry {
  loading: boolean;
  stores: api.ContextStores | null;
  error: string | null;
}

interface ContextState {
  /** Loaded contexts by path ("/global", "/flow/<id>", "/node/<id>"). */
  contexts: Record<api.ContextPath, ContextEntry>;
  load: (path: api.ContextPath) => Promise<void>;
  removeKey: (path: api.ContextPath, store: string, key: string) => Promise<void>;
}

/** Context values shown in the sidebar; loaded on request, the server does not push them. */
export const useContextStore = create<ContextState>((set, get) => {
  const latest = new Map<string, number>();
  const put = (path: string, entry: ContextEntry) => set((state) => ({ contexts: { ...state.contexts, [path]: entry } }));
  return {
    contexts: {},
    load: async (path) => {
      const request = (latest.get(path) ?? 0) + 1;
      latest.set(path, request);
      put(path, { loading: true, stores: get().contexts[path]?.stores ?? null, error: null });
      try {
        const stores = await api.fetchContext(path);
        if (latest.get(path) === request) put(path, { loading: false, stores, error: null });
      } catch (error) {
        if (latest.get(path) !== request) return;
        // A node or flow the server does not know (not saved yet) has no context.
        const unknown = (error as { status?: unknown } | null)?.status === 404;
        put(path, { loading: false, stores: unknown ? {} : null, error: unknown ? null : errorMessage(error) });
      }
    },
    removeKey: async (path, store, key) => {
      await api.deleteContextKey(path, store, key);
      await get().load(path);
    },
  };
});
