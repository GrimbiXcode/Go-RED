import i18n from '../i18n';
import { hasUndeployedChanges, useFlowStore } from './flowStore';
import { generateId } from '../utils/id';
import { useEditorStore } from './editorStore';
import { notify, type ToastLink } from './notificationStore';
import { clipFromSelection, materializeClip, readClipboard, writeClipboard, type Clip } from '../lib/clipboard';
import { containerName, withConfigNodes } from '../lib/configNodes';
import { useLibraryStore } from './libraryStore';
import { useNodeTypesStore } from './nodeTypesStore';
import { usePointStore } from './pointStore';
import { useSharedStore } from './sharedStore';
import { ApiError, fetchConfigNodes, type LibraryKind } from '../utils/api';
import { DASHBOARD_URL, freePointPath, HOME_DASHBOARD } from '../lib/points';
import { createNode } from '../lib/flowDocument';
import { outputPortIds } from '../schema/ports';
import { alignNodes, autoLayout, distributeNodes, type AlignMode, type DistributeAxis } from '../lib/layout';
import type { NodeMetadata } from '../types/node';
import type { FlowNode } from '../types/flow';
import { isPseudoNode } from '../lib/subflows';
import { errorMessage } from '../utils/errors';
import type { LibraryItem } from '../types/generated';

/**
 * Editing commands shared by the keyboard shortcuts, the context menus and
 * the header: they read the stores directly so any surface can trigger
 * them without prop drilling.
 */

const t = (key: string, options?: Record<string, unknown>) => i18n.t(key, options);

/** Deploys the open flow and says how it went. */
export async function deployOpenFlow(): Promise<void> {
  try {
    await useFlowStore.getState().deploy();
    notify('success', t('toast.deployed'));
  } catch (error) {
    notify('error', t('toast.deployFailed', { message: errorMessage(error) }));
  }
}

/** The Deploy button of a toast that says something is not running yet. */
export const deployLink = (): ToastLink => ({ label: t('header.deploy'), onClick: () => void deployOpenFlow() });

/** Deploys the shared config nodes: every flow that uses a changed one goes on with it. */
export async function deploySharedNodes(): Promise<void> {
  try {
    await useSharedStore.getState().deploy();
    notify('success', t('configNodes.deployed'));
  } catch (error) {
    notify('error', t('toast.deployFailed', { message: errorMessage(error) }));
  }
}

export const sharedDeployLink = (): ToastLink => ({ label: t('header.deploy'), onClick: () => void deploySharedNodes() });

/** Makes a config node of the open flow belong to all flows. */
export async function shareConfigNode(id: string): Promise<void> {
  try {
    await useFlowStore.getState().moveConfigNode(id, true);
    notify('success', t('configNodes.movedToAll'));
  } catch (error) {
    notify('error', t('configNodes.moveFailed', { message: errorMessage(error) }));
  }
}

/** Deletes a shared config node after asking, naming the flows that use it; false when it stays. */
export async function removeSharedNode(node: { id: string; type: string; name?: string }): Promise<boolean> {
  try {
    await useFlowStore.getState().flushSave(); // the open flow may just have started using it
    const usedIn = (await fetchConfigNodes()).find((entry) => entry.nodeId === node.id && entry.container.kind === 'shared')?.usedIn ?? [];
    const name = node.name || useNodeTypesStore.getState().nodeTypes.find((type) => type.type === node.type)?.name || node.type;
    const users = usedIn.map(({ container }) => containerName(container)).join(', ');
    if (!window.confirm(users ? t('configNodes.confirmDeleteUsed', { name, users }) : t('configNodes.confirmDelete', { name }))) return false;
    await useSharedStore.getState().removeNode(node.id);
    return true;
  } catch (error) {
    notify('error', t('configNodes.saveFailed', { message: errorMessage(error) }));
    return false;
  }
}

/** The selected nodes, without a subflow's input and output pseudo nodes (they cannot be copied, grouped or moved into a subflow). */
function selection(): string[] {
  return useEditorStore.getState().selectedNodeIds.filter((id) => !isPseudoNode(id));
}

/** Copies the selected nodes and the wires between them to the editor clipboard. */
export function copySelection(): number {
  const { flow } = useFlowStore.getState();
  if (!flow) return 0;
  const clip = clipFromSelection(flow.nodes, flow.connections, selection());
  if (!clip) return 0;
  writeClipboard(clip);
  notify('info', t('toast.copied', { count: clip.nodes.length }));
  return clip.nodes.length;
}

/** Pastes the clipboard at a position (top-left of the pasted group) or slightly offset from the original. */
export function pasteClipboard(at?: { x: number; y: number }): string[] {
  const { flow } = useFlowStore.getState();
  const clip = readClipboard();
  if (!flow || !clip || clip.nodes.length === 0) {
    notify('info', t('toast.nothingToPaste'));
    return [];
  }
  return insertClip(clip, at);
}

/** Adds copies of a clip's nodes, selected, at a position or slightly offset from where they were. */
function insertClip(clip: Clip, at?: { x: number; y: number }): string[] {
  const { addNodes } = useFlowStore.getState();
  let offset = { x: 40, y: 40 };
  if (at) {
    const minX = Math.min(...clip.nodes.map((n) => n.position.x));
    const minY = Math.min(...clip.nodes.map((n) => n.position.y));
    offset = { x: at.x - minX, y: at.y - minY };
  }
  const { nodes, connections } = materializeClip(clip, offset, generateId);
  const ids = addNodes(nodes, connections);
  if (ids.length > 0) {
    useEditorStore.getState().requestSelection(ids);
    notify('success', t('toast.pasted', { count: ids.length }));
  }
  return ids;
}

/** Copies and pastes the selection in one go, offset from the original. */
export function duplicateSelection(): string[] {
  const { flow, addNodes } = useFlowStore.getState();
  if (!flow) return [];
  const clip = clipFromSelection(flow.nodes, flow.connections, selection());
  if (!clip) return [];
  const { nodes, connections } = materializeClip(clip, { x: 40, y: 40 }, generateId);
  const ids = addNodes(nodes, connections);
  if (ids.length > 0) useEditorStore.getState().requestSelection(ids);
  return ids;
}

export function deleteSelection(): void {
  const ids = selection();
  if (ids.length > 0) useFlowStore.getState().removeNodes(ids);
}

/** Enables or disables every selected node (disabled when any is enabled). */
export function toggleSelectionDisabled(): void {
  const { flow, updateNode } = useFlowStore.getState();
  if (!flow) return;
  const ids = selection().filter((id) => id in flow.nodes);
  if (ids.length === 0) return;
  const disable = ids.some((id) => !flow.nodes[id].disabled);
  for (const id of ids) updateNode(id, { disabled: disable });
}

export function alignSelection(mode: AlignMode): void {
  const { flow, moveNodes } = useFlowStore.getState();
  if (!flow) return;
  const nodes = selection().map((id) => flow.nodes[id]).filter(Boolean);
  moveNodes(alignNodes(nodes, mode));
}

export function distributeSelection(axis: DistributeAxis): void {
  const { flow, moveNodes } = useFlowStore.getState();
  if (!flow) return;
  const nodes = selection().map((id) => flow.nodes[id]).filter(Boolean);
  moveNodes(distributeNodes(nodes, axis));
}

/** Lays the whole flow out left to right. */
export function autoLayoutFlow(nodeTypes: NodeMetadata[]): void {
  const { flow, moveNodes } = useFlowStore.getState();
  if (!flow) return;
  const byType = new Map(nodeTypes.map((nt) => [nt.type, nt]));
  const hasPorts = (node: { type: string }) => {
    const meta = byType.get(node.type);
    if (!meta) return true;
    return (meta.inputs?.length ?? 0) > 0 || (meta.outputs?.length ?? 0) > 0 || !!meta.outputsFrom;
  };
  moveNodes(autoLayout(Object.values(flow.nodes), flow.connections, hasPorts));
}

/** Puts the selected nodes into a new group and opens its edit tray. */
export function groupSelectedNodes(): string | null {
  const ids = selection();
  if (ids.length === 0) return null;
  const id = useFlowStore.getState().groupSelection(ids, t('group.defaultName'));
  if (id) useEditorStore.getState().openGroup(id);
  return id;
}

/**
 * Asks for a name and moves the selected nodes into a new subflow, with an
 * instance in their place (one undo step for the flow; the subflow itself
 * stays when undone).
 */
export async function createSubflowFromSelected(): Promise<string | null> {
  const ids = selection();
  if (ids.length === 0) return null;
  const name = window.prompt(t('subflow.namePrompt'), t('subflow.defaultName'))?.trim();
  if (!name) return null;
  try {
    const created = await useFlowStore.getState().createSubflowFromSelection(ids, name);
    if (!created) return null;
    useEditorStore.getState().clearSelection();
    notify('success', t('toast.subflowCreated', { name: created.name }));
    return created.id;
  } catch (error) {
    notify('error', t('toast.subflowCreateFailed', { message: errorMessage(error) }));
    return null;
  }
}

/**
 * Asks for a name and saves an item to the library; asks again before it
 * replaces one. Returns whether it was saved.
 */
async function saveToLibrary(kind: LibraryKind, item: LibraryItem, suggestion = ''): Promise<boolean> {
  const path = window.prompt(t('library.namePrompt'), suggestion)?.trim();
  if (!path) return false;
  const library = useLibraryStore.getState();
  try {
    await library.load(kind);
    const exists = useLibraryStore.getState().entries[kind]?.some((entry) => entry.path === path && !entry.example);
    if (exists && !window.confirm(t('library.confirmReplace', { name: path }))) return false;
    await library.save(kind, path, item);
    notify('success', t('library.saved', { name: path }));
    return true;
  } catch (error) {
    notify('error', t('library.saveFailed', { message: errorMessage(error) }));
    return false;
  }
}

/** Saves the selected nodes, the wires between them and the config nodes they use to the library. */
export async function saveSelectionToLibrary(): Promise<boolean> {
  const { flow } = useFlowStore.getState();
  if (!flow) return false;
  const ids = withConfigNodes(flow.nodes, selection(), useNodeTypesStore.getState().nodeTypes);
  const clip = clipFromSelection(flow.nodes, flow.connections, ids);
  if (!clip) return false;
  return saveToLibrary('flows', { nodes: clip.nodes, connections: clip.connections }, clip.nodes.length === 1 ? clip.nodes[0].name : '');
}

/** Saves the code of a function or a template to the library. */
export const saveTextToLibrary = (kind: LibraryKind, text: string, suggestion?: string): Promise<boolean> => saveToLibrary(kind, { text }, suggestion);

/** Adds the nodes of a library entry to the open flow and brings them into view. */
export async function insertFromLibrary(path: string): Promise<string[]> {
  const item = await useLibraryStore.getState().read('flows', path);
  const { flow } = useFlowStore.getState();
  if (!flow || !item.nodes?.length) return [];
  const ids = insertClip({ version: 1, nodes: item.nodes as Clip['nodes'], connections: (item.connections || []) as Clip['connections'] });
  if (ids.length > 0) useEditorStore.getState().requestReveal({ containerId: flow.id, nodeIds: ids });
  return ids;
}

const metadataOf = (type: string) => useNodeTypesStore.getState().nodeTypes.find((nt) => nt.type === type);
/** Nodes that belong to a data point: point writes it, command takes what was operated. */
const hasPoint = (node: FlowNode | undefined): boolean => node?.type === 'point' || node?.type === 'command';
const pointOf = (node: FlowNode | undefined): string => (node && hasPoint(node) ? String(node.config?.path ?? '').trim() : '');

/** Whether showOnDashboard has something to show: a value that leaves the node, or the point it belongs to. */
export const canShowOnDashboard = (node: FlowNode): boolean => !!pointOf(node) || (!hasPoint(node) && outputPortIds(metadataOf(node.type), node.config).length > 0);

/**
 * Puts what leaves a node (its first output) or runs over a wire on the
 * home dashboard: a point node next to the source, its data point and a
 * tile. A source that has a point node already, or is a command node, only
 * gets the tile. When the
 * flow runs without open changes, the new node is deployed at once;
 * otherwise that is left to the user, who may not want the rest to run yet.
 */
export async function showOnDashboard(source: { nodeId?: string; connectionId?: string }): Promise<string | null> {
  const { flow, subflow } = useFlowStore.getState();
  if (!flow || subflow) return null;
  const wire = flow.connections.find((c) => c.id === source.connectionId);
  const from = flow.nodes[wire?.sourceNode ?? source.nodeId ?? ''];
  if (!from) return null;
  if (!canShowOnDashboard(from)) return null; // the menus do not offer it
  const port = wire?.sourcePort ?? outputPortIds(metadataOf(from.type), from.config)[0];
  const name = from.name || metadataOf(from.type)?.name || from.type;
  const points = usePointStore.getState();

  try {
    let path =
      pointOf(from) ||
      flow.connections
        .filter((c) => c.sourceNode === from.id && c.sourcePort === port)
        .map((c) => pointOf(flow.nodes[c.targetNode]))
        .find(Boolean);
    let deployed = false;
    if (!path) {
      path = await createPointFor(flow.name, name);
      const state = useFlowStore.getState();
      if (state.flow?.id !== flow.id || !state.flow.nodes[from.id]) throw new Error(t('canvas.selectFlow'));
      const clean = state.flow.status === 'running' && !hasUndeployedChanges(state);
      const position = { x: from.position.x + 220, y: from.position.y };
      const taken = Object.values(state.flow.nodes);
      while (taken.some((n) => Math.abs(n.position.x - position.x) < 180 && Math.abs(n.position.y - position.y) < 60)) position.y += 60;
      const node: FlowNode = { ...createNode(generateId(), 'point', position, name), config: { path, property: { type: 'msg', path: 'payload' } } };
      const input = metadataOf('point')?.inputs?.[0]?.id ?? 'input';
      const ids = state.addNodes([node], [{ id: generateId(), sourceNode: from.id, sourcePort: port, targetNode: node.id, targetPort: input }]);
      useEditorStore.getState().requestSelection(ids);
      await points.addTile(HOME_DASHBOARD, { point: path, section: flow.name });
      if (clean) {
        await useFlowStore.getState().deploy('nodes');
        deployed = true;
      }
    } else {
      await points.addTile(HOME_DASHBOARD, { point: path, section: flow.name });
      deployed = flow.status === 'running' && !hasUndeployedChanges(useFlowStore.getState());
    }
    // Without a deploy the tile stays empty: offer it.
    notify(deployed ? 'success' : 'info', t('toast.onDashboard', { name }), 12000, ...(deployed ? [] : [deployLink()]), { label: t('toast.openDashboard'), href: DASHBOARD_URL });
    return path;
  } catch (error) {
    notify('error', t('toast.dashboardFailed', { error: errorMessage(error) }));
    return null;
  }
}

/** Defines a data point with a path nobody uses yet. */
async function createPointFor(flowName: string, name: string): Promise<string> {
  const points = usePointStore.getState();
  const taken = new Set((await points.list()).map((point) => point.path));
  for (;;) {
    const path = freePointPath(flowName, name, taken);
    try {
      await points.create({ path, name, kind: 'auto', limits: {} });
      return path;
    } catch (error) {
      if (!(error instanceof ApiError) || error.status !== 409) throw error;
      taken.add(path); // somebody was faster
    }
  }
}
