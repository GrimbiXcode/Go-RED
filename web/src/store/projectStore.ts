import { create } from 'zustand';
import * as api from '../utils/api';
import type { ProjectVersion } from '../types/generated';
import { useFlowStore } from './flowStore';
import { useSubflowStore } from './subflowStore';

/** The page size of GET /api/project/versions. */
const PAGE = 50;

export type RestoreKind = 'flow' | 'subflow' | 'dashboard';

interface ProjectState {
  /** Saved versions, newest first; null until loaded. */
  versions: ProjectVersion[] | null;
  /** There are older versions than the ones loaded. */
  more: boolean;
  load: () => Promise<void>;
  loadMore: () => Promise<void>;
  /** Saves every flow, subflow, dashboard and data point as a new version. */
  save: (message: string) => Promise<void>;
  /**
   * Makes a flow, subflow or dashboard what it was in a version; the open
   * flow is reloaded. The current state becomes a version first, described
   * by message; without it nothing is restored.
   */
  restore: (version: string, kind: RestoreKind, id: string, message: string) => Promise<void>;
}

/** Saves pending edits; a version without them would not be the current state. */
async function saveDraft(): Promise<void> {
  await useFlowStore.getState().flushSave();
  const { saveState, saveError } = useFlowStore.getState();
  if (saveState === 'error') throw new Error(saveError || 'Saving the flow failed');
}

/** Versions of all flows, kept by the server in a Git repository. */
export const useProjectStore = create<ProjectState>((set, get) => ({
  versions: null,
  more: false,
  load: async () => {
    const versions = await api.fetchVersions();
    set({ versions, more: versions.length === PAGE });
  },
  loadMore: async () => {
    const { versions } = get();
    if (!versions?.length) return;
    const older = await api.fetchVersions(versions[versions.length - 1].hash);
    set({ versions: [...versions, ...older], more: older.length === PAGE });
  },
  save: async (message) => {
    await saveDraft();
    await api.saveVersion(message);
    await get().load();
  },
  restore: async (version, kind, id, message) => {
    await saveDraft();
    try {
      await api.saveVersion(message);
    } catch (error) {
      if (!(error instanceof api.ApiError && error.status === 409)) throw error; // 409: nothing changed since the last one
    }
    await api.restoreVersion({ version, kind, id });
    await get().load();
    if (kind === 'dashboard') return;
    if (kind === 'subflow') await useSubflowStore.getState().loadSubflows();
    else await useFlowStore.getState().loadFlows();
    if (useFlowStore.getState().flow?.id === id) await useFlowStore.getState().reloadDocument();
  },
}));
