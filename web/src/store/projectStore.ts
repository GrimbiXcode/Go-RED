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
  /** Makes a flow, subflow or dashboard what it was in a version; the open flow is reloaded. */
  restore: (version: string, kind: RestoreKind, id: string) => Promise<void>;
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
    await useFlowStore.getState().flushSave();
    await api.saveVersion(message);
    await get().load();
  },
  restore: async (version, kind, id) => {
    await useFlowStore.getState().flushSave();
    await api.restoreVersion({ version, kind, id });
    if (kind === 'dashboard') return;
    if (kind === 'subflow') await useSubflowStore.getState().loadSubflows();
    else await useFlowStore.getState().loadFlows();
    if (useFlowStore.getState().flow?.id === id) await useFlowStore.getState().reloadDocument();
  },
}));
