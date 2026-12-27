import { create } from 'zustand';
import * as api from '../utils/api';
import type { Standby } from '../types/generated';

interface StandbyState {
  /** Whether this server runs its flows; null until known. */
  standby: Standby | null;
  load: () => Promise<void>;
  apply: (standby: Standby) => void;
}

/** This server in its standby group (docs/PROTOCOL.md, "Standby groups"). */
export const useStandbyStore = create<StandbyState>((set) => ({
  standby: null,
  load: async () => {
    try {
      set({ standby: await api.fetchStandby() });
    } catch {
      // The next connection tries again.
    }
  },
  apply: (standby) => set({ standby }),
}));
