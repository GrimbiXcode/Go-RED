import { create } from 'zustand';
import i18n from '../i18n';
import * as api from '../utils/api';
import type { ProjectConflict, ProjectMergeRequest, ProjectMergeResult, ProjectRemoteRequest, ProjectStatus, ProjectVersion } from '../types/generated';
import { changedNames, compareContent } from '../lib/versionDiff';
import { projectError, stoppedFlows, type Resolutions } from '../lib/project';
import { useFlowStore } from './flowStore';
import { useNodeTypesStore } from './nodeTypesStore';
import { SHARED_FLOW_ID, useSharedStore } from './sharedStore';
import { useSubflowStore } from './subflowStore';

/** The page size of GET /api/project/versions. */
const PAGE = 50;

export type RestoreKind = 'flow' | 'subflow' | 'dashboard';
export type MergeKind = 'merge' | 'revert' | 'pick' | 'reset';

/** What is to be brought in, and how the dialog calls it. */
export interface MergeRequest {
  kind: MergeKind;
  version: string;
  /** The branch or the version's message; empty for the Git server. */
  name: string;
  message: string;
}

/** A merge that waits for a decision: what it would do, and what is open. */
export interface MergeOffer {
  request: MergeRequest;
  result: ProjectMergeResult;
  /** Decisions of an earlier round, which did not go through. */
  resolutions: Resolutions;
  error?: string;
}

/** Shows an offer; null means no, and then nothing happens. */
export type Decide = (offer: MergeOffer) => Promise<Resolutions | null>;

export interface SyncResult {
  got: number;
  sent: number;
}

/** Whose history the version list shows (null: the current branch) and of which file. */
export interface HistoryFilter {
  branch: string | null;
  file: string | null;
}

interface ProjectState {
  /** Where the project stands; null until loaded and on a server without versions. */
  status: ProjectStatus | null;
  /** Saved versions, newest first; null until loaded. */
  versions: ProjectVersion[] | null;
  /** There are older versions than the ones loaded. */
  more: boolean;
  filter: HistoryFilter;
  /** Bumped when an operation replaced the drafts: the open flow may be gone. */
  drafts: number;
  /** Bumped when the version list was loaded: compare again. */
  loads: number;
  /** Loads the status alone (status bar). */
  refresh: () => Promise<void>;
  load: () => Promise<void>;
  loadMore: () => Promise<void>;
  setFilter: (filter: Partial<HistoryFilter>) => Promise<void>;
  /** Saves pending edits and says what is in no version yet. */
  settleDraft: () => Promise<ProjectStatus>;
  /** What a version of the unsaved changes is called when nobody describes it. */
  suggestMessage: () => Promise<string>;
  /** Saves a version, of some files only or of everything. */
  save: (message: string, files?: string[]) => Promise<void>;
  /**
   * Makes a flow, subflow or dashboard what it was in a version; the open
   * flow is reloaded. The current state becomes a version first, described
   * by message; without it nothing is restored.
   */
  restore: (version: string, kind: RestoreKind, id: string, message: string) => Promise<void>;
  /** The names of the running flows a version does not have. */
  stoppedBy: (version: string) => Promise<string[]>;
  createBranch: (name: string, from?: string) => Promise<void>;
  switchBranch: (name: string) => Promise<void>;
  deleteBranch: (name: string, force?: boolean) => Promise<void>;
  connect: (remote: ProjectRemoteRequest) => Promise<void>;
  disconnect: () => Promise<void>;
  fetchRemote: () => Promise<void>;
  /** Shows what a merge, revert, pick or reset does, and does it; null when it was called off. */
  merge: (request: MergeRequest, decide: Decide) => Promise<ProjectMergeResult | null>;
  /**
   * Saves a version when something changed, fetches, merges and pushes. It
   * asks only about conflicts and running flows that would go away; null
   * when that was called off.
   */
  sync: (message: string, decide: Decide) => Promise<SyncResult | null>;
}

/** Saves pending edits; a version without them would not be the current state. */
async function saveDraft(): Promise<void> {
  await useFlowStore.getState().flushSave();
  const { saveState, saveError } = useFlowStore.getState();
  if (saveState === 'error') throw new Error(saveError || 'Saving the flow failed');
}

const codeOf = (error: unknown) => (error instanceof api.ApiError ? error.code : undefined);

/** Versions, branches and the Git server of the project, kept by the server in a Git repository. */
export const useProjectStore = create<ProjectState>((set, get) => {
  /** Requests overlap (autosave, focus, dialog): only the newest answer counts. */
  let statusRound = 0;
  let versionsRound = 0;

  const status = async (request: () => Promise<ProjectStatus>): Promise<ProjectStatus> => {
    const round = ++statusRound;
    const next = await request();
    if (round === statusRound) set({ status: next });
    return next;
  };

  const versionFilter = (): api.VersionFilter => {
    const { filter, status: now } = get();
    const head = filter.branch && filter.branch !== now?.branch ? now?.branches.find((branch) => branch.name === filter.branch)?.head : undefined;
    return { head, file: filter.file ?? undefined };
  };

  const loadVersions = async () => {
    const round = ++versionsRound;
    const versions = await api.fetchVersions(versionFilter());
    if (round === versionsRound) set((state) => ({ versions, more: versions.length === PAGE, loads: state.loads + 1 }));
  };

  /** Everything the editor holds of the drafts, after the server replaced them. */
  const reloadDrafts = async () => {
    await Promise.all([useFlowStore.getState().loadFlows(), useSubflowStore.getState().loadSubflows(), useSharedStore.getState().load()]);
    const { flow, flows, subflow, selectedFlowId, reloadDocument, selectFlow } = useFlowStore.getState();
    const exists = subflow ? useSubflowStore.getState().subflows.some(({ id }) => id === subflow.id) : flows.some(({ id }) => id === selectedFlowId);
    if (exists && flow) await reloadDocument();
    else if (exists && selectedFlowId) await selectFlow(selectedFlowId);
    set((state) => ({ drafts: state.drafts + 1 }));
  };

  /** Asks with a preview (always with review, else only when there is something to decide) and merges. */
  const bringIn = async (request: MergeRequest, review: boolean, decide: Decide): Promise<ProjectMergeResult | null> => {
    let resolutions: Resolutions = {};
    let decidedOn: ProjectConflict[] = [];
    let error: string | undefined;
    let ask = review;
    for (let round = 0; ; round++) {
      const body: ProjectMergeRequest = { kind: request.kind, version: request.version, head: get().status?.head ?? '' };
      try {
        const preview = await api.mergeProject({ ...body, preview: true });
        if (preview.upToDate) return preview;
        const conflicts = preview.conflicts || [];
        // Decisions about values that are others by now do not count any more.
        const known = new Map(decidedOn.map((conflict) => [conflict.key, JSON.stringify(conflict)]));
        for (const conflict of conflicts) if (known.has(conflict.key) && known.get(conflict.key) !== JSON.stringify(conflict)) delete resolutions[conflict.key];
        decidedOn = conflicts;
        if (ask || conflicts.length > 0 || stoppedFlows(useFlowStore.getState().flows, preview.after).length > 0) {
          const decided = await decide({ request, result: { ...preview, conflicts }, resolutions, error });
          if (!decided) return null;
          resolutions = { ...decided };
          ask = true;
        }
      } catch (reason) {
        if (codeOf(reason) !== 'moved' || round >= 5) throw reason;
        await status(api.fetchProject);
        continue;
      }
      error = undefined;
      try {
        const result = await api.mergeProject({ ...body, message: request.message, resolutions: Object.fromEntries(Object.entries(resolutions).map(([key, { use, value }]) => [key, { use, value }])) });
        if (result.version) await reloadDrafts();
        if (result.version || result.upToDate) return result;
        ask = true; // conflicts are left
      } catch (reason) {
        // Someone was faster: look at it again. A decision the server refuses stays on the table.
        if (codeOf(reason) === 'moved' && (ask || round < 5)) await status(api.fetchProject);
        else if (Object.keys(resolutions).length > 0) error = projectError(reason);
        else throw reason;
      }
    }
  };

  const saveAll = async (message: string) => {
    await api.saveVersion(message || (await get().suggestMessage()));
    return status(api.fetchProject);
  };

  return {
    status: null,
    versions: null,
    more: false,
    filter: { branch: null, file: null },
    drafts: 0,
    loads: 0,

    refresh: async () => {
      try {
        await status(api.fetchProject);
      } catch (error) {
        if (error instanceof api.ApiError && error.status === 404) set({ status: null });
      }
    },

    load: async () => {
      await get().refresh();
      await loadVersions();
    },

    loadMore: async () => {
      const { versions } = get();
      if (!versions?.length) return;
      const round = versionsRound;
      const older = await api.fetchVersions({ ...versionFilter(), after: versions[versions.length - 1].hash });
      if (round === versionsRound) set({ versions: [...versions, ...older], more: older.length === PAGE });
    },

    setFilter: async (filter) => {
      set((state) => ({ filter: { ...state.filter, ...filter } }));
      await loadVersions();
    },

    settleDraft: async () => {
      await saveDraft();
      return status(api.fetchProject);
    },

    suggestMessage: async () => {
      const head = get().status?.head;
      const [before, after] = await Promise.all([head ? api.fetchVersion(head) : null, api.fetchVersion('current')]);
      return changedNames(compareContent(before, after, useNodeTypesStore.getState().nodeTypes)) || i18n.t('versions.current');
    },

    save: async (message, files) => {
      await saveDraft();
      await (files ? api.saveVersion(message, files) : api.saveVersion(message));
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
      if (id === SHARED_FLOW_ID) await useSharedStore.getState().load();
      else await useFlowStore.getState().loadFlows();
      if (useFlowStore.getState().flow?.id === id) await useFlowStore.getState().reloadDocument();
    },

    stoppedBy: async (version) => stoppedFlows(useFlowStore.getState().flows, await api.fetchVersion(version)),

    createBranch: async (name, from) => {
      await saveDraft();
      const other = !!from && from !== get().status?.head;
      await status(() => api.createBranch(name, from));
      set({ filter: { ...get().filter, branch: null } });
      if (other) await reloadDrafts();
      await loadVersions();
    },

    switchBranch: async (name) => {
      await saveDraft();
      await status(() => api.switchBranch(name));
      set({ filter: { ...get().filter, branch: null } });
      await reloadDrafts();
      await loadVersions();
    },

    deleteBranch: async (name, force) => {
      await status(() => api.deleteBranch(name, force));
      if (get().filter.branch === name) await get().setFilter({ branch: null });
    },

    connect: async (remote) => {
      await status(() => api.setRemote(remote));
    },

    disconnect: async () => {
      await status(api.removeRemote);
      const { filter, status: now } = get();
      if (filter.branch && !now?.branches.some((branch) => branch.name === filter.branch)) await get().setFilter({ branch: null });
    },

    fetchRemote: async () => {
      await status(api.fetchRemote);
    },

    merge: async (request, decide) => {
      await get().settleDraft();
      const result = await bringIn(request, true, decide);
      if (result?.version) await get().load();
      return result;
    },

    sync: async (message, decide) => {
      let now = await get().settleDraft();
      try {
        if (now.changes > 0) await saveAll(message);
        let sent: number | undefined;
        let got = 0;
        for (let attempt = 0; ; attempt++) {
          now = await status(api.fetchRemote);
          // Counted before a merge adds its own version.
          sent ??= now.remote?.ahead ?? 0;
          const behind = now.remote?.behind ?? 0;
          if (now.remote?.head && behind > 0) {
            const merged = await bringIn({ kind: 'merge', version: now.remote.head, name: '', message: i18n.t('project.message.sync') }, false, decide);
            if (!merged) return null;
            got += behind;
            now = await status(api.fetchProject);
          }
          if (!now.head || (now.remote?.head && now.remote.ahead === 0)) return { got, sent: 0 };
          try {
            await status(api.pushProject);
            return { got, sent };
          } catch (error) {
            if (codeOf(error) !== 'rejected' || attempt > 0) throw error;
          }
        }
      } finally {
        await get()
          .load()
          .catch(() => undefined);
      }
    },
  };
});
