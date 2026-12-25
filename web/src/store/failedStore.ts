import { create } from 'zustand';
import * as api from '../utils/api';
import type { FailedMessage, FailedMessages, ResendResult } from '../types/generated';

interface FailedStoreState {
  list: (flowId: string, before?: string) => Promise<FailedMessages>;
  /** A message with its content. */
  read: (flowId: string, id: string) => Promise<FailedMessage>;
  /** Sends one message again, or all. What becomes of it arrives as flow:failed. */
  resend: (flowId: string, id?: string) => Promise<ResendResult>;
  remove: (flowId: string, id?: string) => Promise<void>;
}

/** The failed messages the server keeps. The editor keeps no copy, only their number (runtimeStore). */
export const useFailedStore = create<FailedStoreState>(() => ({
  list: (flowId, before) => api.fetchFailed(flowId, before),
  read: (flowId, id) => api.fetchFailedMessage(flowId, id),
  resend: (flowId, id) => api.resendFailed(flowId, id),
  remove: (flowId, id) => api.deleteFailed(flowId, id),
}));
