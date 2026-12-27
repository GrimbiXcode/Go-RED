import { create } from 'zustand';
import i18n from '../i18n';
import type { Flow, FlowNode, NodeConnection } from '../types/flow';
import type { FlowSummary } from '../types/api';
import type { DeployResponse, FlowStatusEvent, ProjectConflict, ProjectResolution, Subflow } from '../types/generated';
import * as api from '../utils/api';
import type { DeployMode, ImportCredentials, ImportResult } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { generateId } from '../utils/id';
import * as ops from '../lib/flowDocument';
import type { FlowDocument, GroupPatch, NodeMove, NodePatch, UpdateNodeOptions } from '../lib/flowDocument';
import {
  IN_NODE,
  SUBFLOW_IN_TYPE,
  SUBFLOW_OUT_TYPE,
  SUBFLOW_TYPE_PREFIX,
  flowToSubflow,
  isPseudoNode,
  outNodeId,
  outputCount,
  planSubflowFromSelection,
  replaceWithInstance,
  subflowToFlow,
} from '../lib/subflows';
import { areaForNew, loadAreas, mayDeploy, mayDevelop, useAccessStore } from '../lib/access';
import { rebaseDocument } from '../lib/rebase';
import { same } from '../lib/flowDiff';
import { useSubflowStore } from './subflowStore';
import { selectSharedModified, SHARED_FLOW_ID, useSharedStore } from './sharedStore';
import { selectTrayOpen, useEditorStore } from './editorStore';
import { notify } from './notificationStore';
import { createAutosave } from './autosave';
import { type History, canRedo, canUndo, emptyHistory, pushHistory, redoHistory, undoHistory } from './history';

/**
 * The flow store: the flow list, the open flow as an undoable working copy,
 * and deploy.
 *
 * There is exactly one write path: every edit changes the working copy in
 * this store (undoable), and the working copy is saved to the server with a
 * debounced PUT of the whole flow (`autosave.ts`). The server keeps that as
 * the flow's draft definition; the running instance only changes on Deploy.
 * So "dirty" means "the draft differs from what is running", never
 * "unsaved". The edits themselves are the pure functions in
 * `lib/flowDocument.ts`; node types live in `nodeTypesStore.ts`.
 *
 * The open document can also be a subflow (`selectSubflow`): then `flow`
 * is its flow-shaped working copy (`lib/subflows.ts`, with input and output
 * pseudo nodes), `subflow` holds the definition's other fields, saves go
 * to `PUT /api/subflows/{id}` and there is nothing to deploy.
 *
 * Others can change the same document. Without unsaved edits the working
 * copy follows them (`syncDocument`). A save that somebody else overtook
 * (409) is merged by the server from `base`, the working copy and what is
 * there now, and saved again; only what both changed differently is asked
 * (`conflict`). While an edit tray is open neither happens, because the tray
 * holds the node as it was when it was opened.
 */

export type SaveState = 'idle' | 'pending' | 'saving' | 'error';

export { AUTOSAVE_DELAY_MS } from './autosave';

/** What both sides changed differently, against the revision it was compared with. */
export interface SaveConflict {
  revision?: string;
  items: ProjectConflict[];
}

export interface FlowState {
  flows: FlowSummary[];
  flowsLoading: boolean;
  flowsError: string | null;

  selectedFlowId: string | null;
  flow: Flow | null;
  flowLoading: boolean;
  flowError: string | null;

  /** The open subflow's definition (name, env, ...) while a subflow is open; null for a flow. */
  subflow: Subflow | null;

  /** The version the working copy started from, as the server has it. */
  base: Flow | Subflow | null;
  history: History;
  saveState: SaveState;
  saveError: string | null;
  /** Bumped on every local edit. */
  editVersion: number;
  /** editVersion the last successful save covered. */
  savedVersion: number;
  /** editVersion at the time of the last deploy in this session. */
  deployedVersion: number;
  /** Someone else changed the same things; saving stops until resolveConflict. */
  conflict: SaveConflict | null;
  /** Whether deploys restart every node of a running flow or only the modified ones (remembered in the browser). */
  deployMode: DeployMode;

  loadFlows: () => Promise<void>;
  selectFlow: (flowId: string | null) => Promise<void>;
  /** Opens a subflow for editing in place of a flow. */
  selectSubflow: (subflowId: string) => Promise<void>;
  /** Changes the open subflow's name, description, category, color, icon or env (not undoable, autosaved). */
  updateSubflowMeta: (patch: Partial<Pick<Subflow, 'name' | 'description' | 'category' | 'color' | 'icon' | 'env'>>) => void;
  /** Gives the open subflow an input or none, and `outputs` outputs (undoable). */
  setSubflowPorts: (hasInput: boolean, outputs: number) => void;
  /** Moves the selected nodes into a new subflow and puts an instance in their place; returns the subflow. */
  createSubflowFromSelection: (ids: string[], name: string) => Promise<Subflow | null>;
  /** Makes a config node of the open flow belong to all flows, or a shared one to this flow. Close its tray first. */
  moveConfigNode: (nodeId: string, toShared: boolean) => Promise<void>;
  groupSelection: (ids: string[], name?: string) => string | null;
  ungroup: (groupId: string) => void;
  moveGroup: (groupId: string, dx: number, dy: number) => void;
  updateGroup: (groupId: string, patch: GroupPatch) => void;
  createFlow: (name: string, description?: string) => Promise<Flow>;
  deleteFlow: (flowId: string) => Promise<void>;
  /** Imports a Go-RED or Node-RED file and refreshes the flow list. */
  importFlow: (file: File, credentials?: ImportCredentials) => Promise<ImportResult>;
  renameFlow: (name: string, description?: string) => void;
  /** Changes the open flow's own settings (not undoable, autosaved). */
  updateFlowConfig: (patch: Partial<Flow['config']>) => void;
  /** Renames any flow, open or not. */
  renameFlowById: (flowId: string, name: string) => Promise<void>;
  /** Creates a copy of a flow (nodes, connections, config) next to it. */
  duplicateFlow: (flowId: string) => Promise<Flow>;
  /** Persists a new tab order. */
  reorderFlows: (orderedIds: string[]) => Promise<void>;
  flushSave: (options?: { keepalive?: boolean }) => Promise<void>;
  /** Deploys the open flow; `mode` overrides the chosen deploy mode. */
  deploy: (mode?: DeployMode) => Promise<void>;
  /** Deploys the open flow (when it can be deployed), every other running flow changed since its deploy and the shared config nodes; returns how many flows were deployed. */
  deployAll: () => Promise<number>;
  /** Restarts every running flow in full (and retries failed ones); returns how many were deployed. */
  restartAll: () => Promise<number>;
  setDeployMode: (mode: DeployMode) => void;
  /** Settles the save conflict and saves; asks again (a new `conflict`) when there is something new to decide. */
  resolveConflict: (resolutions: Record<string, ProjectResolution>) => Promise<void>;
  /** Takes over what others changed in the open document, unless it is at `revision` already. */
  syncDocument: (revision?: string) => Promise<void>;
  /** Goes back to what a deploy made run, with the dependencies in restore. */
  rollback: (deploy: number, restore: string[]) => Promise<void>;
  /** Loads the open flow or subflow again after the server changed it (a restored version). */
  reloadDocument: () => Promise<void>;
  undeploy: () => Promise<void>;

  addNode: (type: string, position: { x: number; y: number }, name?: string) => string | null;
  /** Adds several nodes (with their ids) and the connections between them in one undo step. */
  addNodes: (nodes: FlowNode[], connections: NodeConnection[]) => string[];
  removeNodes: (ids: string[]) => void;
  moveNodes: (moves: NodeMove[]) => void;
  /** Moves nodes by a delta (arrow keys). */
  nudgeNodes: (ids: string[], dx: number, dy: number) => void;
  updateNode: (id: string, patch: NodePatch, options?: UpdateNodeOptions) => void;
  /** Adds a node of `type` in the middle of a connection, rewiring both ends. */
  insertNodeOnEdge: (type: string, connectionId: string, position: { x: number; y: number }) => string | null;
  /** Rewires a connection through an existing, unconnected node. */
  spliceNodeIntoEdge: (nodeId: string, connectionId: string) => void;
  addConnection: (connection: Omit<NodeConnection, 'id'>) => void;
  removeConnections: (ids: string[]) => void;
  undo: () => void;
  redo: () => void;

  applyFlowStatus: (event: FlowStatusEvent) => void;
  applyFlowList: (flows: FlowSummary[]) => void;
  applyFlowDeleted: (flowId: string) => void;
}

function documentOf(flow: Flow): FlowDocument {
  const doc: FlowDocument = { nodes: flow.nodes, connections: flow.connections };
  if (flow.groups && Object.keys(flow.groups).length > 0) doc.groups = flow.groups;
  return doc;
}

/** The flow with a document's nodes, connections and groups. */
function withDocument(flow: Flow, doc: FlowDocument): Flow {
  const next: Flow = { ...flow, nodes: doc.nodes, connections: doc.connections, groups: doc.groups };
  if (!doc.groups) delete next.groups;
  return next;
}

function summaryFromFlow(flow: Flow): FlowSummary {
  return {
    id: flow.id,
    name: flow.name,
    description: flow.description,
    status: flow.status,
    order: flow.order,
    nodeCount: Object.keys(flow.nodes || {}).length,
    createdAt: flow.createdAt,
    updatedAt: flow.updatedAt,
    deployedAt: flow.deployedAt,
  };
}

function replaceSummary(flows: FlowSummary[], summary: FlowSummary): FlowSummary[] {
  const index = flows.findIndex((flow) => flow.id === summary.id);
  if (index === -1) return [...flows, summary];
  const next = flows.slice();
  next[index] = { ...next[index], ...summary };
  return next;
}

/** What the server is sent for the working copy. */
const wireOf = (flow: Flow, subflow: Subflow | null): Flow | Subflow => (subflow ? flowToSubflow(flow, subflow) : flow);

/** The state for a definition as the server sent it. */
function opened(wire: Flow | Subflow, asSubflow: boolean): Pick<FlowState, 'flow' | 'subflow' | 'base'> {
  return asSubflow ? { subflow: wire as Subflow, flow: subflowToFlow(wire as Subflow), base: wire } : { subflow: null, flow: wire as Flow, base: wire };
}

const trayOpen = () => selectTrayOpen(useEditorStore.getState());

/** Where unsaved edits wait while the page is left to sign in. */
const UNSAVED_KEY = 'go-red.unsaved';

interface Unsaved {
  /** As in `wanted`. */
  key: string;
  base: Flow | Subflow;
  document: Flow | Subflow;
}

/** The unsaved edits kept for the document `key`, once. */
function takeUnsaved(key: string): Unsaved | null {
  try {
    const kept = JSON.parse(window.sessionStorage.getItem(UNSAVED_KEY) ?? 'null') as Unsaved | null;
    if (kept?.key !== key) return null;
    window.sessionStorage.removeItem(UNSAVED_KEY);
    return kept;
  } catch {
    return null;
  }
}

/** Merges of one save in a row, when others keep being faster. */
const MAX_MERGES = 5;

const initialDocumentState = {
  base: null as Flow | Subflow | null,
  history: emptyHistory(),
  saveState: 'idle' as SaveState,
  saveError: null,
  editVersion: 0,
  savedVersion: 0,
  deployedVersion: 0,
  conflict: null as SaveConflict | null,
};

const DEPLOY_MODE_KEY = 'go-red.deployMode';

function storedDeployMode(): DeployMode {
  try {
    return globalThis.localStorage?.getItem(DEPLOY_MODE_KEY) === 'nodes' ? 'nodes' : 'full';
  } catch {
    return 'full';
  }
}

const initialState = {
  flows: [] as FlowSummary[],
  flowsLoading: false,
  flowsError: null,
  selectedFlowId: null,
  flow: null,
  flowLoading: false,
  flowError: null,
  subflow: null as Subflow | null,
  deployMode: 'full' as DeployMode,
  ...initialDocumentState,
};

const closedFlowState = { selectedFlowId: null, flow: null, flowLoading: false, flowError: null, subflow: null, ...initialDocumentState };

/** What was asked for last ("flow:<id>"), so a slower earlier load does not win. */
let wanted: string | null = null;
/** An overtaken save waits for the edit tray to close. */
let deferred = false;

const autosave = createAutosave(() => {
  void useFlowStore.getState().flushSave();
});

export const useFlowStore = create<FlowState>((set, get) => {
  /** Whether the login may change the open document; says so if not. */
  const editable = (): boolean => {
    if (selectEditable(get())) return true;
    notify('info', i18n.t('access.readOnlyHint'));
    return false;
  };

  /** Applies an undoable document change and schedules an autosave. */
  const commit = (mutate: (current: FlowDocument) => FlowDocument | null): boolean => {
    const { flow, history } = get();
    if (!flow) return false;
    const current = documentOf(flow);
    const next = mutate(current);
    if (!next || !editable()) return false;
    set((state) => ({
      flow: state.flow ? withDocument(state.flow, next) : state.flow,
      history: pushHistory(history, current),
      editVersion: state.editVersion + 1,
      saveState: 'pending',
    }));
    autosave.schedule();
    return true;
  };

  /** Applies a document from the undo/redo stack (not itself recorded). */
  const restore = (document: FlowDocument, history: History) => {
    if (!editable()) return;
    set((state) => ({
      flow: state.flow ? withDocument(state.flow, document) : state.flow,
      history,
      editVersion: state.editVersion + 1,
      saveState: 'pending',
    }));
    autosave.schedule();
  };

  /** Applies the results of a deploy across flows; returns how many flows run now. Throws when the shared config nodes could not be deployed. */
  const applyDeployResults = (results: DeployResponse[]): number => {
    for (const result of results) get().applyFlowStatus(result);
    const shared = results.find((result) => result.flowId === SHARED_FLOW_ID);
    if (shared) void useSharedStore.getState().load();
    if (shared?.message) throw new Error(shared.message);
    return results.filter((result) => result !== shared && result.status === 'running' && !result.message).length;
  };

  /** Saves before the document `next` is opened; false when yet another one is wanted meanwhile. */
  const leaveDocument = async (next: string): Promise<boolean> => {
    await get().flushSave();
    while (get().conflict && wanted === next) {
      await new Promise<void>((resolve) => {
        const stop = useFlowStore.subscribe((state) => {
          if (state.conflict) return;
          stop();
          resolve();
        });
      });
      await get().flushSave();
    }
    return wanted === next;
  };

  /** Saves everything, or throws. */
  const saveAll = async (failed: string) => {
    await get().flushSave();
    if (deferred) throw new Error(i18n.t('conflict.tray'));
    if (get().saveState === 'error') throw new Error(get().saveError || failed);
  };

  /** Puts `next` in place of the working copy, which saved ones do not have to be told about; undo keeps what others changed. */
  const takeOver = (next: Flow | Subflow, current: Flow | Subflow, saved: boolean) =>
    set((state) => {
      if (!state.flow) return state;
      const to = opened(next, !!state.subflow);
      const [before, after] = [documentOf(state.flow), documentOf(to.flow!)];
      const { name, description, config } = state.flow;
      const changed = !same([before, name, description, config, state.subflow?.env], [after, to.flow!.name, to.flow!.description, to.flow!.config, to.subflow?.env]);
      const rebase = (doc: FlowDocument) => rebaseDocument(doc, before, after);
      const editVersion = state.editVersion + (changed ? 1 : 0);
      return {
        ...to,
        base: current,
        flows: to.subflow ? state.flows : replaceSummary(state.flows, summaryFromFlow(to.flow!)),
        history: same(before, after) ? state.history : { past: state.history.past.map(rebase), future: state.history.future.map(rebase) },
        editVersion,
        savedVersion: saved ? editVersion : state.savedVersion,
        conflict: null,
        saveError: null,
      };
    });

  /** Merges the working copy with what the server has; false when that needs a decision. */
  const merge = async (resolutions: Record<string, ProjectResolution>): Promise<boolean> => {
    const { flow, subflow, base, editVersion, conflict } = get();
    if (!flow || !base) return false;
    const ask = async (settled: Record<string, ProjectResolution>) =>
      subflow
        ? api.mergeSubflow(flow.id, { base: base as Subflow, ours: flowToSubflow(flow, subflow), resolutions: settled })
        : api.mergeFlow(flow.id, { base: base as Flow, ours: flow, resolutions: settled });
    let result = await ask(resolutions);
    // Decisions about another version than the current one are not for sure still right.
    if (conflict && conflict.revision !== result.current.revision) result = await ask({});
    if (get().flow?.id !== flow.id) return false;
    if (get().editVersion !== editVersion) {
      // Edited meanwhile: the next save is refused again and merges that, too.
      set({ conflict: null });
      return true;
    }
    if (result.conflicts.length > 0) {
      set({ conflict: { revision: result.current.revision, items: result.conflicts }, saveState: 'error', saveError: i18n.t('conflict.title') });
      return false;
    }
    takeOver(result.merged, result.current, false);
    return true;
  };

  /** Opens what the server sent, with the edits that were kept for it; saving merges them. */
  const open = (key: string, wire: Flow | Subflow, asSubflow: boolean) => {
    const kept = takeUnsaved(key);
    if (!kept) {
      set({ ...opened(wire, asSubflow), flowLoading: false });
      return;
    }
    const document = asSubflow ? kept.document : { ...(kept.document as Flow), status: (wire as Flow).status, deployedAt: (wire as Flow).deployedAt };
    set({ ...opened(document, asSubflow), base: kept.base, flowLoading: false, editVersion: 1, saveState: 'pending' });
    autosave.schedule();
  };

  const save = async (flowId: string, keepalive?: boolean): Promise<void> => {
    for (let merges = 0; ; merges++) {
      const { flow, subflow, editVersion: version } = get();
      if (!flow || flow.id !== flowId) return;
      const sent = wireOf(flow, subflow);
      try {
        if (subflow) {
          const saved = await api.updateSubflow(flowId, sent as Subflow, { keepalive });
          useSubflowStore.getState().applySubflow(saved);
          set((state) => {
            if (!state.subflow || state.subflow.id !== flowId) return state;
            return {
              subflow: { ...state.subflow, updatedAt: saved.updatedAt, revision: saved.revision },
              base: sent,
              savedVersion: version,
              saveState: state.editVersion !== version ? 'pending' : 'idle',
              saveError: null,
            };
          });
          return;
        }
        const saved = await api.updateFlow(
          flowId,
          {
            name: flow.name,
            description: flow.description,
            nodes: flow.nodes,
            connections: flow.connections,
            groups: flow.groups || {},
            config: flow.config,
            baseRevision: flow.revision,
          },
          { keepalive }
        );
        set((state) => {
          if (!state.flow || state.flow.id !== flowId) return state;
          const nextFlow = {
            ...state.flow,
            status: saved.status,
            updatedAt: saved.updatedAt,
            deployedAt: saved.deployedAt,
            revision: saved.revision,
          };
          return {
            flow: nextFlow,
            flows: replaceSummary(state.flows, summaryFromFlow(nextFlow)),
            base: sent,
            savedVersion: version,
            saveState: state.editVersion !== version ? 'pending' : 'idle',
            saveError: null,
          };
        });
        return;
      } catch (error) {
        if ((error as { status?: unknown } | null)?.status !== 409 || merges === MAX_MERGES) throw error; // api.ApiError
      }
      if (get().flow?.id !== flowId) return;
      if (trayOpen()) {
        deferred = true;
        set({ saveState: 'pending' });
        return;
      }
      if (!(await merge({}))) return;
    }
  };

  return {
    ...initialState,
    deployMode: storedDeployMode(),

    loadFlows: async () => {
      set({ flowsLoading: true, flowsError: null });
      try {
        const flows = await api.fetchFlows();
        set({ flows, flowsLoading: false });
      } catch (error) {
        set({ flowsLoading: false, flowsError: errorMessage(error) });
      }
    },

    selectFlow: async (flowId) => {
      const key = `flow:${flowId}`;
      wanted = key;
      if (flowId === get().selectedFlowId && (get().flow || get().flowLoading)) return;
      if (!(await leaveDocument(key))) return;
      if (flowId === null) {
        set(closedFlowState);
        return;
      }
      set({ selectedFlowId: flowId, flowLoading: true, flowError: null, flow: null, subflow: null, ...initialDocumentState });
      try {
        const flow = await api.fetchFlow(flowId);
        if (wanted !== key || get().selectedFlowId !== flowId) return;
        open(key, flow, false);
      } catch (error) {
        if (wanted !== key || get().selectedFlowId !== flowId) return;
        set({ flowLoading: false, flowError: errorMessage(error) });
      }
    },

    selectSubflow: async (subflowId) => {
      const key = `subflow:${subflowId}`;
      wanted = key;
      if (get().subflow?.id === subflowId && get().flow) return;
      if (!(await leaveDocument(key))) return;
      set({ ...closedFlowState, flowLoading: true });
      try {
        const subflow = await api.fetchSubflow(subflowId);
        if (wanted !== key) return;
        open(key, subflow, true);
      } catch (error) {
        if (wanted !== key) return;
        set({ flowLoading: false, flowError: errorMessage(error) });
      }
    },

    updateSubflowMeta: (patch) => {
      const { subflow, flow } = get();
      if (!subflow || !flow) return;
      const next = { ...subflow, ...patch };
      if (patch.name !== undefined) next.name = patch.name.trim() || subflow.name;
      if (JSON.stringify(next) === JSON.stringify(subflow) || !editable()) return;
      set((state) => ({
        subflow: next,
        flow: state.flow ? { ...state.flow, name: next.name, description: next.description || '' } : state.flow,
        editVersion: state.editVersion + 1,
        saveState: 'pending',
      }));
      autosave.schedule();
    },

    setSubflowPorts: (hasInput, outputs) => {
      if (!get().subflow) return;
      commit((doc) => {
        const nodes = { ...doc.nodes };
        let connections = doc.connections;
        let changed = false;
        const ids = Object.values(doc.nodes).filter((n) => !isPseudoNode(n.id));
        const right = Math.max(400, ...ids.map((n) => n.position.x + 220));
        if (hasInput && !nodes[IN_NODE]) {
          nodes[IN_NODE] = ops.createNode(IN_NODE, SUBFLOW_IN_TYPE, { x: 20, y: 40 });
          changed = true;
        } else if (!hasInput && nodes[IN_NODE]) {
          delete nodes[IN_NODE];
          connections = connections.filter((c) => c.sourceNode !== IN_NODE);
          changed = true;
        }
        const current = outputCount(doc.nodes);
        for (let k = current; k < outputs; k++) {
          nodes[outNodeId(k)] = ops.createNode(outNodeId(k), SUBFLOW_OUT_TYPE, { x: right, y: 40 + k * 60 }, String(k + 1));
          changed = true;
        }
        for (let k = outputs; k < current; k++) {
          const id = outNodeId(k);
          delete nodes[id];
          connections = connections.filter((c) => c.targetNode !== id);
          changed = true;
        }
        return changed ? { ...doc, nodes, connections } : null;
      });
    },

    createSubflowFromSelection: async (ids, name) => {
      const { flow } = get();
      if (!flow) return null;
      const plan = planSubflowFromSelection(flow, ids);
      if (!plan) return null;
      const created = await useSubflowStore.getState().createSubflow({
        name,
        nodes: plan.nodes,
        connections: plan.connections,
        inputs: plan.inputs,
        outputs: plan.outputs,
      });
      const instance = ops.createNode(generateId(), `${SUBFLOW_TYPE_PREFIX}${created.id}`, plan.position);
      commit((doc) => replaceWithInstance(doc, plan, instance, generateId));
      return created;
    },

    moveConfigNode: async (nodeId, toShared) => {
      const { flow, subflow } = get();
      if (!flow || subflow) throw new Error('No flow selected');
      await saveAll('Saving the flow failed');
      const moved = await useSharedStore.getState().move(flow.id, nodeId, toShared);
      if (get().flow?.id === flow.id) await get().syncDocument(moved.revision);
    },

    groupSelection: (ids, name) => {
      const id = generateId();
      return commit((doc) => ops.groupItems(doc, ids, id, name || '')) ? id : null;
    },

    ungroup: (groupId) => {
      commit((doc) => ops.ungroup(doc, groupId));
    },

    moveGroup: (groupId, dx, dy) => {
      commit((doc) => ops.moveGroup(doc, groupId, dx, dy));
    },

    updateGroup: (groupId, patch) => {
      commit((doc) => ops.updateGroup(doc, groupId, patch));
    },

    createFlow: async (name, description) => {
      const area = areaForNew(get().selectedFlowId);
      const flow = await api.createFlow({ name, description, ...(area && { area }) });
      if (area) await loadAreas();
      set((state) => ({ flows: replaceSummary(state.flows, summaryFromFlow(flow)) }));
      return flow;
    },

    deleteFlow: async (flowId) => {
      if (get().selectedFlowId === flowId) {
        autosave.cancel();
      }
      await api.deleteFlow(flowId);
      get().applyFlowDeleted(flowId);
    },

    importFlow: async (file, credentials) => {
      const result = credentials ? await api.importFlow(file, credentials) : await api.importFlow(file);
      await get().loadFlows();
      if (result.subflows.length > 0) await useSubflowStore.getState().loadSubflows();
      if (result.shared?.created.length) await useSharedStore.getState().load();
      return result;
    },

    renameFlow: (name, description) => {
      const { flow } = get();
      if (!flow) return;
      const nextName = name.trim() || flow.name;
      const nextDescription = description ?? flow.description;
      if ((nextName === flow.name && nextDescription === flow.description) || !editable()) return;
      set((state) => ({
        flow: state.flow ? { ...state.flow, name: nextName, description: nextDescription } : state.flow,
        flows: state.flows.map((f) => (f.id === flow.id ? { ...f, name: nextName, description: nextDescription } : f)),
        editVersion: state.editVersion + 1,
        saveState: 'pending',
      }));
      autosave.schedule();
    },

    updateFlowConfig: (patch) => {
      const { flow } = get();
      if (!flow || get().subflow) return;
      const config = { ...flow.config, ...patch };
      if (JSON.stringify(config) === JSON.stringify(flow.config) || !editable()) return;
      set((state) => ({
        flow: state.flow ? { ...state.flow, config } : state.flow,
        editVersion: state.editVersion + 1,
        saveState: 'pending',
      }));
      autosave.schedule();
    },

    renameFlowById: async (flowId, name) => {
      const trimmed = name.trim();
      if (!trimmed) return;
      if (get().flow?.id === flowId) {
        get().renameFlow(trimmed);
        return;
      }
      const saved = await api.updateFlow(flowId, { name: trimmed });
      set((state) => ({ flows: replaceSummary(state.flows, summaryFromFlow(saved)) }));
    },

    duplicateFlow: async (flowId) => {
      if (get().flow?.id === flowId) await get().flushSave();
      const source = await api.fetchFlow(flowId);
      const area = areaForNew(flowId);
      const created = await api.createFlow({ name: i18n.t('tabs.copyName', { name: source.name }), description: source.description, ...(area && { area }) });
      if (area) await loadAreas();
      const copy = await api.updateFlow(created.id, { nodes: source.nodes, connections: source.connections, groups: source.groups || {}, config: source.config });
      set((state) => ({ flows: replaceSummary(state.flows, summaryFromFlow(copy)) }));
      return copy;
    },

    reorderFlows: async (orderedIds) => {
      const current = get().flows;
      const rank = new Map(orderedIds.map((id, index) => [id, index]));
      const next = [...current].sort((a, b) => (rank.get(a.id) ?? 1e9) - (rank.get(b.id) ?? 1e9)).map((flow, index) => ({ ...flow, order: index + 1 }));
      set({ flows: next });
      await Promise.all(
        next.filter((flow) => current.find((f) => f.id === flow.id)?.order !== flow.order).map((flow) => api.updateFlow(flow.id, { order: flow.order }))
      );
    },

    flushSave: async (options = {}) => {
      autosave.cancel();
      // Of several callers waiting together only one saves; the others wait for that save, too.
      do await autosave.idle();
      while (autosave.isSaving());
      const { flow, editVersion, savedVersion } = get();
      if (get().conflict) return;
      deferred = false;
      if (!flow || editVersion === savedVersion) {
        if (get().saveState === 'pending') set({ saveState: 'idle' });
        return;
      }
      set({ saveState: 'saving' });
      try {
        await autosave.run(() => save(flow.id, options.keepalive));
      } catch (error) {
        set({ saveState: 'error', saveError: errorMessage(error) });
        return;
      }
      if (get().flow?.id === flow.id && get().saveState === 'pending' && !deferred) {
        autosave.schedule();
      }
    },

    deploy: async (mode) => {
      const flowId = get().selectedFlowId;
      if (!flowId || get().subflow) throw new Error('No flow selected');
      await saveAll('Saving the flow failed');
      const revision = get().flow?.revision;
      // What runs afterwards is what is on the screen, not what somebody else saved just now.
      const response = await api.deployFlow(flowId, mode ?? get().deployMode, revision).catch(async (error) => {
        if ((error as { status?: unknown } | null)?.status !== 409) throw error;
        await get().syncDocument();
        throw get().flow?.revision === revision ? error : new Error(i18n.t('access.changedBeforeDeploy'));
      });
      set((state) => {
        const flow =
          state.flow && state.flow.id === flowId
            ? {
                ...state.flow,
                status: response.status,
                updatedAt: response.updatedAt || state.flow.updatedAt,
                deployedAt: response.deployedAt || state.flow.deployedAt,
              }
            : state.flow;
        return {
          flow,
          flows: flow && flow.id === flowId ? replaceSummary(state.flows, summaryFromFlow(flow)) : state.flows,
          deployedVersion: state.editVersion,
        };
      });
    },

    rollback: async (deploy, restore) => {
      const flowId = get().selectedFlowId;
      if (!flowId || get().subflow) throw new Error('No flow selected');
      await saveAll('Saving the flow failed');
      await api.rollbackFlow(flowId, { deploy, restore, mode: get().deployMode });
      if (get().flow?.id === flowId) await get().reloadDocument();
    },

    deployAll: async () => {
      let count = 0;
      const inSubflow = !!get().subflow;
      const access = useAccessStore.getState();
      if (selectCanDeploy(get()) && mayDeploy(access, get().flow?.id)) {
        await get().deploy();
        count++;
      } else if (inSubflow) {
        await saveAll('Saving the subflow failed');
      }
      // The save of a subflow just now may have changed flows the list does not show as changed yet.
      if (inSubflow || selectModifiedOtherFlows(get()).some(({ id }) => mayDeploy(access, id)) || (mayDeploy(access) && selectSharedModified(useSharedStore.getState()))) {
        const response = await api.deployAllFlows(get().deployMode === 'nodes' ? 'nodes' : 'flows');
        count += applyDeployResults(response.results.filter((result) => result.flowId !== get().selectedFlowId));
      }
      return count;
    },

    restartAll: async () => {
      await saveAll('Saving the flow failed');
      const response = await api.deployAllFlows('full');
      if (response.results.some((result) => result.flowId === get().selectedFlowId)) {
        set({ deployedVersion: get().editVersion });
      }
      return applyDeployResults(response.results);
    },

    setDeployMode: (mode) => {
      try {
        globalThis.localStorage?.setItem(DEPLOY_MODE_KEY, mode);
      } catch {
        // Not remembered; the choice still holds for this page.
      }
      set({ deployMode: mode });
    },

    resolveConflict: async (resolutions) => {
      if (!get().conflict) return;
      if (!(await autosave.run(() => merge(resolutions)))) return;
      set({ saveState: 'pending' });
      await get().flushSave();
    },

    syncDocument: async (revision) => {
      do await autosave.idle();
      while (autosave.isSaving());
      const { flow, subflow, conflict, editVersion } = get();
      const known = (subflow ?? flow)?.revision;
      if (!flow || conflict || trayOpen() || (revision && revision === known)) return;
      if (editVersion !== get().savedVersion) {
        // The save merges; one that waited for the edit tray has no timer.
        if (!autosave.isScheduled()) autosave.schedule();
        return;
      }
      try {
        await autosave.run(async () => {
          const current = subflow ? await api.fetchSubflow(flow.id) : await api.fetchFlow(flow.id);
          const now = get();
          if (now.flow?.id !== flow.id || now.editVersion !== editVersion || current.revision === known || trayOpen()) return;
          takeOver(current, current, true);
        });
      } catch {
        // Not reachable: the next event or connection tries again.
      }
    },

    reloadDocument: async () => {
      const { flow, subflow } = get();
      if (!flow) return;
      const current = subflow ? await api.fetchSubflow(subflow.id) : await api.fetchFlow(flow.id);
      if (get().flow?.id === current.id) set({ ...initialDocumentState, ...opened(current, !!subflow) });
    },

    undeploy: async () => {
      const flowId = get().selectedFlowId;
      if (!flowId) throw new Error('No flow selected');
      const response = await api.undeployFlow(flowId);
      get().applyFlowStatus({
        flowId,
        status: response.status,
        updatedAt: response.updatedAt,
        deployedAt: response.deployedAt,
      });
    },

    addNode: (type, position, name) => {
      const id = generateId();
      return commit((doc) => ops.addNode(doc, ops.createNode(id, type, position, name || ''))) ? id : null;
    },

    addNodes: (incoming, connections) => {
      let ids: string[] = [];
      commit((doc) => {
        const result = ops.addNodes(doc, incoming, connections);
        if (!result) return null;
        ids = result.ids;
        return result.doc;
      });
      return ids;
    },

    removeNodes: (ids) => {
      commit((doc) => ops.removeNodes(doc, ids, isPseudoNode));
    },

    moveNodes: (moves) => {
      commit((doc) => ops.moveNodes(doc, moves));
    },

    nudgeNodes: (ids, dx, dy) => {
      commit((doc) => ops.nudgeNodes(doc, ids, dx, dy));
    },

    updateNode: (id, patch, options) => {
      commit((doc) => ops.updateNode(doc, id, patch, options));
    },

    insertNodeOnEdge: (type, connectionId, position) => {
      const id = generateId();
      return commit((doc) => ops.insertNodeOnEdge(doc, ops.createNode(id, type, position), connectionId)) ? id : null;
    },

    spliceNodeIntoEdge: (nodeId, connectionId) => {
      commit((doc) => ops.spliceNodeIntoEdge(doc, nodeId, connectionId));
    },

    addConnection: (connection) => {
      commit((doc) => ops.addConnection(doc, connection));
    },

    removeConnections: (ids) => {
      commit((doc) => ops.removeConnections(doc, ids));
    },

    undo: () => {
      const { flow, history } = get();
      if (!flow) return;
      const result = undoHistory(history, documentOf(flow));
      if (result) restore(result.document, result.history);
    },

    redo: () => {
      const { flow, history } = get();
      if (!flow) return;
      const result = redoHistory(history, documentOf(flow));
      if (result) restore(result.document, result.history);
    },

    applyFlowStatus: (event) =>
      set((state) => {
        const flows = state.flows.map((f) =>
          f.id === event.flowId
            ? {
                ...f,
                status: event.status,
                updatedAt: event.updatedAt || f.updatedAt,
                deployedAt: event.deployedAt || f.deployedAt,
              }
            : f
        );
        const flow =
          state.flow && state.flow.id === event.flowId
            ? {
                ...state.flow,
                status: event.status,
                updatedAt: event.updatedAt || state.flow.updatedAt,
                deployedAt: event.deployedAt || state.flow.deployedAt,
              }
            : state.flow;
        // Deployed by somebody else, as it is here.
        const deployed = !!event.deployedAt && event.deployedAt !== state.flow?.deployedAt;
        if (flow?.id === event.flowId && deployed && event.revision === flow.revision && state.editVersion === state.savedVersion) {
          return { flows, flow, deployedVersion: state.editVersion };
        }
        return { flows, flow };
      }),

    applyFlowList: (flows) => set({ flows }),

    applyFlowDeleted: (flowId) =>
      set((state) => ({
        flows: state.flows.filter((f) => f.id !== flowId),
        ...(state.selectedFlowId === flowId ? closedFlowState : {}),
      })),
  };
});

// Selectors --------------------------------------------------------------

export const selectCanUndo = (state: FlowState) => canUndo(state.history);
export const selectCanRedo = (state: FlowState) => canRedo(state.history);

/** True when the draft was saved after the last deploy. */
function updatedSinceDeploy(flow: Pick<FlowSummary, 'updatedAt' | 'deployedAt'>): boolean {
  return !!flow.deployedAt && Date.parse(flow.updatedAt) > Date.parse(flow.deployedAt);
}

/**
 * True when a listed flow is running and its draft changed since it was
 * deployed: the tab's dirty dot and the "deploy all" candidates.
 */
export function isSummaryModified(flow: Pick<FlowSummary, 'status' | 'updatedAt' | 'deployedAt'>): boolean {
  return flow.status === 'running' && updatedSinceDeploy(flow);
}

/**
 * The modified running flows other than the open one. Returns a new array;
 * components should wrap it in `useMemo` over `flows` and `selectedFlowId`
 * rather than subscribe to it directly.
 */
export function selectModifiedOtherFlows(state: Pick<FlowState, 'flows' | 'selectedFlowId'>): FlowSummary[] {
  return state.flows.filter((f) => f.id !== state.selectedFlowId && isSummaryModified(f));
}

/** True when the open flow's draft differs from what is (or was last) deployed. */
export function hasUndeployedChanges(state: Pick<FlowState, 'flow' | 'editVersion' | 'deployedVersion' | 'savedVersion' | 'saveState'>): boolean {
  const { flow } = state;
  if (!flow) return false;
  if (state.editVersion !== state.deployedVersion) return true;
  if (state.saveState === 'error') return true;
  if (!flow.deployedAt) return true;
  return updatedSinceDeploy(flow);
}

/** Whether the login may change the open document. */
export const selectEditable = ({ flow, subflow }: Pick<FlowState, 'flow' | 'subflow'>, access = useAccessStore.getState()): boolean =>
  !flow || mayDevelop(access, subflow ? undefined : flow.id);

/** selectEditable, followed. */
export function useEditable(): boolean {
  const id = useFlowStore((state) => (state.subflow ? '' : state.flow?.id));
  return useAccessStore((state) => id === undefined || mayDevelop(state, id));
}

export const selectCanDeploy = (state: FlowState) =>
  !!state.flow && !state.subflow && (state.flow.status !== 'running' || hasUndeployedChanges(state));

export const selectCanUndeploy = (state: FlowState) => !!state.flow && !state.subflow && state.flow.status === 'running';

/** Test helper: clears pending autosave timers, in-flight bookkeeping and state. */
export function __resetFlowStoreForTests(): void {
  autosave.reset();
  deferred = false;
  wanted = null;
  useFlowStore.setState(initialState);
}

/** Keeps unsaved edits of the open document in this tab, for when it is opened again after signing in. */
export function keepUnsaved(): void {
  const { flow, subflow, base, editVersion, savedVersion } = useFlowStore.getState();
  if (!flow || !base || editVersion === savedVersion) return;
  const kept: Unsaved = { key: `${subflow ? 'subflow' : 'flow'}:${flow.id}`, base, document: wireOf(flow, subflow) };
  try {
    window.sessionStorage.setItem(UNSAVED_KEY, JSON.stringify(kept));
  } catch {
    return; // The browser asks before it leaves the page.
  }
  autosave.cancel();
  useFlowStore.setState({ savedVersion: editVersion, saveState: 'idle' });
}
