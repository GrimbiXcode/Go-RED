import { create } from 'zustand';

export type SidebarTab = 'info' | 'debug' | 'context' | 'config' | 'points' | 'failed';

/** A node (or several) to select and bring into view, once its flow is open. */
export interface RevealRequest {
  /** The flow or subflow the nodes live in. */
  containerId: string;
  nodeIds: string[];
  /** Also open the edit tray of the (first) node. */
  openConfig?: boolean;
}

interface EditorState {
  /** IDs of the nodes currently selected on the canvas. */
  selectedNodeIds: string[];
  /** Node whose configuration tray is open, if any. */
  configNodeId: string | null;
  /** Config node of all flows (sharedStore) whose tray is open, if any. */
  sharedConfigId: string | null;
  /** Group whose edit tray is open, if any (only one tray at a time). */
  configGroupId: string | null;
  /** Whether the open subflow's properties tray is shown. */
  showSubflowProperties: boolean;
  /** Open sidebar tab, or null when the sidebar is collapsed. */
  sidebarTab: SidebarTab | null;
  showExport: boolean;
  showImport: boolean;
  showShortcuts: boolean;
  /** Query of the open search dialog, or null when it is closed. */
  searchQuery: string | null;
  /** The dialog that compares the draft with what runs. */
  showChanges: boolean;
  /** The dialog with the earlier deploys of the open flow. */
  showDeploys: boolean;
  /** The library of flow parts. */
  showLibrary: boolean;
  showVersions: boolean;
  /** Survives resetForFlow, because it is set before the flow opens. */
  pendingReveal: RevealRequest | null;
  /** Node type the canvas should add in the middle of what is visible (a click in the palette). */
  pendingAdd: string | null;
  /** Nodes the canvas should select on its next render (after a paste). */
  pendingSelection: string[] | null;

  setSelection: (ids: string[]) => void;
  clearSelection: () => void;
  openConfig: (nodeId: string) => void;
  /** Opens the tray of a config node that belongs to all flows. */
  openSharedConfig: (nodeId: string) => void;
  closeConfig: () => void;
  openGroup: (groupId: string) => void;
  setShowSubflowProperties: (show: boolean) => void;
  setSidebarTab: (tab: SidebarTab | null) => void;
  toggleSidebarTab: (tab: SidebarTab) => void;
  setShowExport: (show: boolean) => void;
  setShowImport: (show: boolean) => void;
  setShowShortcuts: (show: boolean) => void;
  /** Opens the search dialog, optionally with a query. */
  openSearch: (query?: string) => void;
  closeSearch: () => void;
  setShowChanges: (show: boolean) => void;
  setShowDeploys: (show: boolean) => void;
  setShowLibrary: (show: boolean) => void;
  setShowVersions: (show: boolean) => void;
  requestReveal: (request: RevealRequest) => void;
  clearReveal: () => void;
  requestAdd: (type: string) => void;
  clearAdd: () => void;
  requestSelection: (ids: string[]) => void;
  clearPendingSelection: () => void;
  /** Forget UI state that belongs to a flow when another flow is opened. */
  resetForFlow: () => void;
}

const sameIds = (a: string[], b: string[]) => a.length === b.length && a.every((id, i) => id === b[i]);

/** One tray at a time. */
const noTray = { configNodeId: null, sharedConfigId: null, configGroupId: null, showSubflowProperties: false };

/** UI-only editor state: selection, open panels, dialogs. Never persisted. */
export const useEditorStore = create<EditorState>((set) => ({
  selectedNodeIds: [],
  configNodeId: null,
  sharedConfigId: null,
  configGroupId: null,
  showSubflowProperties: false,
  sidebarTab: 'info',
  showExport: false,
  showImport: false,
  showShortcuts: false,
  searchQuery: null,
  showChanges: false,
  showDeploys: false,
  showLibrary: false,
  showVersions: false,
  pendingReveal: null,
  pendingAdd: null,
  pendingSelection: null,

  setSelection: (ids) =>
    set((state) => (sameIds(state.selectedNodeIds, ids) ? state : { selectedNodeIds: ids })),
  clearSelection: () => set((state) => (state.selectedNodeIds.length === 0 ? state : { selectedNodeIds: [] })),
  openConfig: (nodeId) => set({ ...noTray, configNodeId: nodeId }),
  openSharedConfig: (nodeId) => set({ ...noTray, sharedConfigId: nodeId }),
  closeConfig: () => set(noTray),
  openGroup: (groupId) => set({ ...noTray, configGroupId: groupId }),
  setShowSubflowProperties: (show) => set({ ...noTray, showSubflowProperties: show }),
  setSidebarTab: (tab) => set({ sidebarTab: tab }),
  toggleSidebarTab: (tab) => set((state) => ({ sidebarTab: state.sidebarTab === tab ? null : tab })),
  setShowExport: (show) => set({ showExport: show }),
  setShowImport: (show) => set({ showImport: show }),
  setShowShortcuts: (show) => set({ showShortcuts: show }),
  openSearch: (query = '') => set({ searchQuery: query }),
  closeSearch: () => set({ searchQuery: null }),
  setShowChanges: (show) => set({ showChanges: show }),
  setShowDeploys: (show) => set({ showDeploys: show }),
  setShowLibrary: (show) => set({ showLibrary: show }),
  setShowVersions: (show) => set({ showVersions: show }),
  requestReveal: (request) => set({ pendingReveal: request }),
  clearReveal: () => set({ pendingReveal: null }),
  requestAdd: (type) => set({ pendingAdd: type }),
  clearAdd: () => set({ pendingAdd: null }),
  requestSelection: (ids) => set({ pendingSelection: ids, selectedNodeIds: ids }),
  clearPendingSelection: () => set({ pendingSelection: null }),
  resetForFlow: () => set({ ...noTray, selectedNodeIds: [], pendingAdd: null, pendingSelection: null }),
}));

/** An edit tray of the open document is open: it holds a node, group or subflow as it was when it was opened. */
export const selectTrayOpen = (state: Pick<EditorState, 'configNodeId' | 'configGroupId' | 'showSubflowProperties'>) =>
  !!state.configNodeId || !!state.configGroupId || state.showSubflowProperties;
