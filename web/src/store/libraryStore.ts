import { create } from 'zustand';
import * as api from '../utils/api';
import type { LibraryKind } from '../utils/api';
import type { LibraryEntry, LibraryItem } from '../types/generated';

interface LibraryState {
  /** Entries per kind, once loaded. */
  entries: Partial<Record<LibraryKind, LibraryEntry[]>>;
  load: (kind: LibraryKind) => Promise<void>;
  read: (kind: LibraryKind, path: string) => Promise<LibraryItem>;
  save: (kind: LibraryKind, path: string, item: LibraryItem) => Promise<void>;
  remove: (kind: LibraryKind, path: string) => Promise<void>;
}

/** The server's library: parts of flows, function code and templates. */
export const useLibraryStore = create<LibraryState>((set, get) => ({
  entries: {},
  load: async (kind) => {
    const list = await api.fetchLibrary(kind);
    set((state) => ({ entries: { ...state.entries, [kind]: list } }));
  },
  read: (kind, path) => api.fetchLibraryItem(kind, path),
  save: async (kind, path, item) => {
    await api.saveLibraryItem(kind, path, item);
    await get().load(kind);
  },
  remove: async (kind, path) => {
    await api.deleteLibraryItem(kind, path);
    await get().load(kind);
  },
}));
