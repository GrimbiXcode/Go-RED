import { create } from 'zustand';
import * as api from '../utils/api';
import type { AddTileRequest, PointDefinition, PointState, PointUsage } from '../types/generated';

interface PointStoreState {
  list: () => Promise<PointState[]>;
  /** A point, or null when nobody has defined or written it. */
  read: (path: string) => Promise<PointState | null>;
  /** Which nodes and dashboards use each point. */
  usage: () => Promise<PointUsage[]>;
  remove: (path: string) => Promise<void>;
  create: (point: PointDefinition) => Promise<void>;
  save: (point: PointDefinition) => Promise<void>;
  addTile: (dashboardId: string, tile: AddTileRequest) => Promise<void>;
}

/** The server's data points and dashboards. The editor keeps no copy: values change all the time. */
export const usePointStore = create<PointStoreState>(() => ({
  list: () => api.fetchPoints(),
  read: async (path) => {
    try {
      return await api.fetchPoint(path);
    } catch (error) {
      if (error instanceof api.ApiError && error.status === 404) return null;
      throw error;
    }
  },
  usage: () => api.fetchPointUsage(),
  remove: async (path) => {
    await api.deletePoint(path);
  },
  create: async (point) => {
    await api.createPoint(point);
  },
  save: async (point) => {
    await api.savePoint(point);
  },
  addTile: async (dashboardId, tile) => {
    await api.addTile(dashboardId, tile);
  },
}));
