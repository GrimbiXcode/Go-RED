import { create } from 'zustand';
import type { Flow, FlowNode } from '../types/flow';
import type { NodePatch } from '../lib/flowDocument';
import { createNode } from '../lib/flowDocument';
import { same } from '../lib/flowDiff';
import * as api from '../utils/api';
import { generateId } from '../utils/id';

/** The reserved flow whose nodes are the config nodes of all flows (docs/PROTOCOL.md, "Shared config nodes"). */
export const SHARED_FLOW_ID = '_shared';

/** Somebody else changed or deleted the node since `opened`; `current` is what it is now. */
export class OvertakenError extends Error {
  constructor(readonly current: FlowNode | undefined) {
    super('The node was changed meanwhile');
    this.name = 'OvertakenError';
  }
}

/** How often a change is applied again when others keep being faster. */
const MAX_TRIES = 5;

interface SharedState {
  /** The draft of the shared config nodes; null until loaded. */
  flow: Flow | null;
  load: () => Promise<void>;
  /** Follows a flow:status event about them. */
  sync: (revision?: string, deployedAt?: string) => Promise<void>;
  /** Adds a shared config node; returns its id. */
  addNode: (type: string) => Promise<string>;
  /** Saves what an edit tray changed in the node it was opened with; OvertakenError when that is not current any more. */
  saveNode: (opened: FlowNode, patch: NodePatch) => Promise<void>;
  removeNode: (id: string) => Promise<void>;
  /** Moves a config node of a flow to the shared ones or back; returns the flow. Both must be saved. */
  move: (flowId: string, nodeId: string, toShared: boolean) => Promise<Flow>;
  deploy: () => Promise<void>;
}

/**
 * The config nodes that belong to all flows. They are saved at once, not
 * with the autosave of the open flow, and cannot be undone. Requests run one
 * after the other, so an older answer never replaces a newer one.
 */
export const useSharedStore = create<SharedState>((set, get) => {
  let last: Promise<unknown> = Promise.resolve();
  const inTurn = <T>(task: () => Promise<T>): Promise<T> => {
    const result = last.then(task);
    last = result.catch(() => undefined);
    return result;
  };

  const fetch = async (): Promise<Flow> => {
    const flow = await api.fetchFlow(SHARED_FLOW_ID);
    set({ flow });
    return flow;
  };

  const change = (mutate: (nodes: Record<string, FlowNode>) => Record<string, FlowNode>) =>
    inTurn(async () => {
      let base = get().flow ?? (await fetch());
      for (let tries = 1; ; tries++) {
        try {
          set({ flow: await api.updateFlow(SHARED_FLOW_ID, { nodes: mutate(base.nodes), baseRevision: base.revision }) });
          return;
        } catch (error) {
          if (!(error instanceof api.ApiError) || error.status !== 409 || tries === MAX_TRIES) throw error;
          base = await fetch();
        }
      }
    });

  return {
    flow: null,

    load: () =>
      inTurn(async () => {
        try {
          await fetch();
        } catch {
          // Not reachable or not allowed: the next event or connection tries again.
        }
      }),

    sync: async (revision, deployedAt) => {
      const { flow, load } = get();
      if (!flow || !revision || revision !== flow.revision || (deployedAt && deployedAt !== flow.deployedAt)) await load();
    },

    addNode: async (type) => {
      const id = generateId();
      await change((nodes) => ({ ...nodes, [id]: createNode(id, type, { x: 0, y: 0 }) }));
      return id;
    },

    saveNode: (opened, patch) =>
      change((nodes) => {
        const current = nodes[opened.id];
        if (!current || !same(current, opened)) throw new OvertakenError(current);
        return { ...nodes, [opened.id]: { ...current, ...patch } };
      }),

    removeNode: (id) => change(({ [id]: _removed, ...rest }) => rest),

    move: (flowId, nodeId, toShared) =>
      inTurn(async () => {
        const moved = await api.moveConfigNode(flowId, nodeId, toShared);
        set({ flow: moved.shared as Flow });
        return moved.flow as Flow;
      }),

    deploy: () =>
      inTurn(async () => {
        await api.deployFlow(SHARED_FLOW_ID, 'nodes');
        await fetch();
      }),
  };
});

/** Something about the shared config nodes does not run yet. */
export const selectSharedModified = ({ flow }: Pick<SharedState, 'flow'>): boolean =>
  !!flow?.deployedAt && Date.parse(flow.updatedAt) > Date.parse(flow.deployedAt);
