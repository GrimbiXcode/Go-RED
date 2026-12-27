import { fetchAccess, limitedToAreas, loadAreas, useAccessStore } from '../lib/access';
import { useAuthStore } from '../lib/auth';
import { wsClient } from '../lib/wsClient';
import { useFlowStore } from './flowStore';
import { useRuntimeStore } from './runtimeStore';
import { SHARED_FLOW_ID, useSharedStore } from './sharedStore';
import { notify } from './notificationStore';
import { useStandbyStore } from './standbyStore';
import { useSubflowStore } from './subflowStore';
import { deployLink } from './editorActions';
import { selectTrayOpen, useEditorStore } from './editorStore';
import type { Subflow } from '../types/generated';
import i18n from '../i18n';

/**
 * Routes server-originated WebSocket events into the stores, keeps the
 * runtime subscription in step with the open flow, and opens the
 * connection. Call once when the app mounts; the returned function detaches
 * everything again.
 */
export function bindServerEvents(): () => void {
  const unsubscribers = [
    wsClient.subscribe('flow:status', (data) => {
      if (data?.flowId === SHARED_FLOW_ID) {
        void useSharedStore.getState().sync(data.revision, data.deployedAt);
      } else if (data && typeof data.flowId === 'string' && typeof data.status === 'string') {
        useFlowStore.getState().applyFlowStatus({
          flowId: data.flowId,
          status: data.status,
          updatedAt: data.updatedAt,
          deployedAt: data.deployedAt,
          revision: data.revision,
        });
        useRuntimeStore.getState().applyFlowStatus(data.flowId, data.status);
        const { flow, syncDocument } = useFlowStore.getState();
        if (data.revision && flow?.id === data.flowId) void syncDocument(data.revision);
      }
    }),
    wsClient.subscribe('flow:list', (data) => {
      if (data && Array.isArray(data.flows)) {
        useFlowStore.getState().applyFlowList(data.flows);
        // Somebody may have moved a flow into an area of this login or out of it.
        if (limitedToAreas(useAccessStore.getState())) void loadAreas();
      }
    }),
    wsClient.subscribe('subflow:list', (data) => {
      if (data && Array.isArray(data.subflows)) {
        useSubflowStore.getState().applySubflows(data.subflows);
        const { subflow, syncDocument } = useFlowStore.getState();
        const current = subflow && (data.subflows as Subflow[]).find(({ id }) => id === subflow.id);
        if (current?.revision) void syncDocument(current.revision);
      }
    }),
    wsClient.subscribe('standby', (data) => {
      if (data && typeof data.active === 'boolean') useStandbyStore.getState().apply(data);
    }),
    wsClient.subscribe('flow:delete', (data) => {
      if (data && typeof data.flowId === 'string') {
        useFlowStore.getState().applyFlowDeleted(data.flowId);
        useRuntimeStore.getState().forgetFlow(data.flowId);
      }
    }),
    wsClient.subscribe('flow:snapshot', (data) => {
      if (data && typeof data.flowId === 'string') {
        useRuntimeStore.getState().applySnapshot(data);
        useRuntimeStore.getState().setSubscribed(data.flowId, true);
      }
    }),
    wsClient.subscribe('node:status', (data) => {
      if (data && typeof data.flowId === 'string' && typeof data.nodeId === 'string' && data.status) {
        useRuntimeStore.getState().applyNodeStatus(data.flowId, data.nodeId, data.status);
      }
    }),
    wsClient.subscribe('debug:message', (data) => {
      if (data && typeof data.flowId === 'string' && typeof data.id === 'string') {
        useRuntimeStore.getState().applyDebugMessage(data);
      }
    }),
    wsClient.subscribe('flow:metrics', (data) => {
      if (data && typeof data.flowId === 'string' && data.nodes) {
        useRuntimeStore.getState().applyMetrics(data.flowId, data.nodes);
      }
    }),
    wsClient.subscribe('flow:failed', (data) => {
      if (data && typeof data.flowId === 'string' && typeof data.total === 'number') {
        useRuntimeStore.getState().applyFailed(data.flowId, data.total);
      }
    }),
    wsClient.subscribe('error', (data) => {
      const message = (data && (data.message || data.error)) || 'Server error';
      // The running version of the flow does not have the node like this (engine.InjectMessage).
      if (data?.error === 'failed to inject message' && /not deployed|not found|is disabled|has no input/.test(message)) {
        notify('info', i18n.t('toast.nodeNotRunning'), undefined, deployLink());
        return;
      }
      notify('error', String(message));
    }),
  ];

  // Runtime events only arrive for subscribed flows: follow the open flow
  // and re-subscribe after every (re)connect. What the shared config nodes
  // report concerns whatever is open.
  const subscribeToShared = () => void wsClient.send('subscribe', { flowId: SHARED_FLOW_ID }).catch(() => undefined);
  let subscribedFlowId: string | null = null;
  const subscribeTo = (flowId: string | null) => {
    if (subscribedFlowId && subscribedFlowId !== flowId) {
      void wsClient.send('unsubscribe', { flowId: subscribedFlowId }).catch(() => undefined);
      useRuntimeStore.getState().setSubscribed(subscribedFlowId, false);
    }
    subscribedFlowId = flowId;
    if (flowId) {
      void wsClient.send('subscribe', { flowId }).catch(() => undefined);
    }
  };

  const unsubscribeFlowChanges = useFlowStore.subscribe((state, previous) => {
    if (state.selectedFlowId !== previous.selectedFlowId) {
      subscribeTo(state.selectedFlowId);
    }
  });

  // What others changed waits while an edit tray is open.
  const unsubscribeTrays = useEditorStore.subscribe((state, previous) => {
    if (selectTrayOpen(previous) && !selectTrayOpen(state)) void useFlowStore.getState().syncDocument();
  });

  let wasConnected = wsClient.getState().connected;
  let attempts = 0;
  const unsubscribeConnection = wsClient.onStateChange((state) => {
    if (state.connected && !wasConnected && subscribedFlowId) {
      void wsClient.send('subscribe', { flowId: subscribedFlowId }).catch(() => undefined);
    }
    if (state.connected && !wasConnected) {
      subscribeToShared();
      void useSharedStore.getState().load();
      void useStandbyStore.getState().load();
      if (useAccessStore.getState().access) void loadAreas();
      // A save that failed while the server was away is made up for.
      const { saveState, flushSave, syncDocument } = useFlowStore.getState();
      if (saveState === 'error') void flushSave();
      else void syncDocument();
    }
    // A socket does not say why it closed; the login may have ended.
    if (state.attempts > attempts && !useAuthStore.getState().required) void fetchAccess();
    attempts = state.attempts;
    wasConnected = state.connected;
  });

  wsClient.connect();
  if (wasConnected) {
    subscribeToShared();
    void useStandbyStore.getState().load();
  }
  subscribeTo(useFlowStore.getState().selectedFlowId);

  return () => {
    for (const unsubscribe of unsubscribers) unsubscribe();
    unsubscribeFlowChanges();
    unsubscribeTrays();
    unsubscribeConnection();
  };
}
