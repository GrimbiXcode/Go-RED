import { useSyncExternalStore } from 'react';
import { wsClient, type ConnectionState } from '../lib/wsClient';

/**
 * The state of the editor's single WebSocket connection
 * (`lib/wsClient.ts`), re-rendering on every change. It neither opens nor
 * closes the socket: `store/bindServerEvents.ts` connects once at startup.
 */
export function useConnectionState(): ConnectionState {
  return useSyncExternalStore(wsClient.onStateChange, wsClient.getState, wsClient.getState);
}
