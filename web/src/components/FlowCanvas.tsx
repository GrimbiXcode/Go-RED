import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ReactFlow,
  Background,
  Controls,
  MiniMap,
  SelectionMode,
  useNodesState,
  useEdgesState,
  useNodesInitialized,
  useReactFlow,
  useUpdateNodeInternals,
  type Connection,
  type Edge,
  type InternalNode,
  type Node,
  type NodeTypes,
  type OnDelete,
  type OnNodeDrag,
  type OnSelectionChangeParams,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import '../styles/reactflow-overrides.css';
import { editorKeysBlocked } from '../lib/keyboard';
import { useTranslation } from 'react-i18next';
import {
  AlignCenterHorizontal,
  AlignCenterVertical,
  AlignEndHorizontal,
  AlignEndVertical,
  AlignHorizontalDistributeCenter,
  AlignStartHorizontal,
  AlignStartVertical,
  AlignVerticalDistributeCenter,
  BookMarked,
  ClipboardPaste,
  Boxes,
  Copy,
  CopyPlus,
  Gauge,
  Group as GroupIcon,
  LayoutGrid,
  Maximize,
  Plus,
  Power,
  Settings,
  SquareDashedMousePointer,
  Trash2,
  Ungroup as UngroupIcon,
  Unlink,
} from 'lucide-react';
import type { Flow, FlowNode, NodeConnection, NodeRegistry } from '../types/flow';
import type { NodeMetadata } from '../types/node';
import type { Group } from '../types/generated';
import { useEditable, useFlowStore } from '../store/flowStore';
import { mayPublish, useAccessStore } from '../lib/access';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { useEditorStore } from '../store/editorStore';
import { useRuntimeStore } from '../store/runtimeStore';
import { useSubflowStore } from '../store/subflowStore';
import {
  alignSelection,
  autoLayoutFlow,
  canShowOnDashboard,
  copySelection,
  createSubflowFromSelected,
  deleteSelection,
  distributeSelection,
  duplicateSelection,
  groupSelectedNodes,
  pasteClipboard,
  saveSelectionToLibrary,
  showOnDashboard,
  toggleSelectionDisabled,
} from '../store/editorActions';
import { hasClipboard } from '../lib/clipboard';
import { freePosition, GRID } from '../lib/layout';
import { NodeComponent } from './NodeComponent';
import { InjectNode } from './InjectNode';
import { DebugNode } from './DebugNode';
import { ContextMenu, type ContextMenuItem } from './ContextMenu';
import { QuickAdd } from './QuickAdd';
import type { CanvasNode } from './canvasTypes';
import { GroupNode, groupCanvasId, isGroupCanvasId, type GroupCanvasNode } from './GroupNode';
import { isPseudoNode, placeableTypes, subflowIdOf } from '../lib/subflows';
import { isMissingType, missingNodeType, outputPortsFor } from '../schema/ports';
import { getCategoryColor } from '../utils/nodeCategories';

const nodeTypeComponents: NodeTypes = {
  default: NodeComponent,
  inject: InjectNode,
  debug: DebugNode,
  'gr-group': GroupNode,
};

/** Anything on the canvas: flow nodes and group frames. */
type AnyCanvasNode = CanvasNode | GroupCanvasNode;

const isGroupNode = (node: AnyCanvasNode): node is GroupCanvasNode => node.type === 'gr-group';

export function flowNodeToCanvasNode(flowNode: FlowNode, nodeTypes: NodeRegistry, flowId?: string, connections: NodeConnection[] = [], typesLoaded = false): CanvasNode {
  const position = flowNode.position || { x: 0, y: 0 };
  const metadata: NodeMetadata | null = nodeTypes[flowNode.type] || null;
  const missing = isMissingType(flowNode.type, metadata, typesLoaded);
  const registered = flowNode.type in nodeTypeComponents;

  return {
    id: flowNode.id,
    type: registered ? flowNode.type : 'default',
    position,
    // A subflow's input and output pseudo nodes stay until the ports change.
    ...(isPseudoNode(flowNode.id) ? { deletable: false } : {}),
    data: {
      label: flowNode.name || metadata?.name || flowNode.type,
      node: flowNode,
      metadata,
      outputs: outputPortsFor(missing ? missingNodeType(flowNode, connections) : metadata, flowNode.config),
      missing,
      flowId,
    },
  };
}

/**
 * The frames of a flow's groups, outer groups first so nested frames and
 * then the nodes draw on top of them.
 */
export function groupsToCanvasNodes(groups: Record<string, Group> | undefined): GroupCanvasNode[] {
  if (!groups) return [];
  const parent = new Map<string, string>();
  for (const g of Object.values(groups)) for (const member of g.nodes) parent.set(member, g.id);
  const depth = (id: string) => {
    let d = 0;
    for (let p = parent.get(id); p && d < 64; p = parent.get(p)) d++;
    return d;
  };
  return Object.values(groups)
    .map((g) => ({ g, d: depth(g.id) }))
    .sort((a, b) => a.d - b.d || a.g.id.localeCompare(b.g.id))
    .map(({ g }) => ({
      id: groupCanvasId(g.id),
      type: 'gr-group' as const,
      position: { x: g.x, y: g.y },
      width: g.w,
      height: g.h,
      style: { width: g.w, height: g.h },
      zIndex: -1,
      data: { group: g },
    }));
}

/** The canvas ids a group drags along: its nodes and nested frames, at any depth. */
export function groupContents(groups: Record<string, Group>, groupId: string): string[] {
  const out: string[] = [];
  const walk = (id: string, depth: number) => {
    const g = groups[id];
    if (!g || depth > 64) return;
    for (const member of g.nodes) {
      if (groups[member]) {
        out.push(groupCanvasId(member));
        walk(member, depth + 1);
      } else {
        out.push(member);
      }
    }
  };
  walk(groupId, 0);
  return out;
}

export function connectionToEdge(connection: NodeConnection): Edge {
  return {
    id: connection.id,
    source: connection.sourceNode,
    target: connection.targetNode,
    sourceHandle: connection.sourcePort,
    targetHandle: connection.targetPort,
  };
}

/**
 * Merges nodes derived from the flow into the current canvas node list,
 * keeping the on-screen position of nodes that are being dragged and the
 * current selection, so a store update arriving mid-drag never yanks a
 * node back or drops the selection.
 */
export function mergeCanvasNodes<N extends Node>(current: N[], incoming: N[]): N[] {
  const byId = new Map(current.map((node) => [node.id, node]));
  return incoming.map((node) => {
    const existing = byId.get(node.id);
    if (!existing) return node;
    return {
      ...node,
      position: existing.dragging ? existing.position : node.position,
      selected: existing.selected,
      dragging: existing.dragging,
      // xyflow hides a node until it has measured it; a store update must not
      // throw the measurement away, or the node blinks (and can stay hidden
      // when the re-measure races the next update).
      measured: existing.measured,
    };
  });
}

/** Whether a node is measured but xyflow has no positions of its ports, so it cannot draw its wires. */
export const lostPorts = (node: Node, internal: InternalNode | undefined): boolean => !!node.measured?.width && !!internal && !internal.internals.handleBounds;

/** What the context menus offer on a flow one may only look at. */
const VIEW_ITEMS = ['select-all', 'fit', 'configure', 'edit-subflow', 'copy'];

/** The wire under a screen point, if any (edges carry their id as data-id). */
export function edgeIdAt(clientX: number, clientY: number): string | null {
  if (typeof document === 'undefined' || typeof document.elementsFromPoint !== 'function') return null;
  for (const element of document.elementsFromPoint(clientX, clientY)) {
    const edge = element.closest('.react-flow__edge');
    if (edge) return edge.getAttribute('data-id');
  }
  return null;
}

interface MenuState {
  x: number;
  y: number;
  kind: 'node' | 'edge' | 'pane' | 'group';
  id?: string;
  flowPosition?: { x: number; y: number };
}

export interface FlowCanvasProps {
  flow: Flow | null;
  /** Opens a subflow for editing (context menu of an instance). */
  onEditSubflow?: (subflowId: string) => void;
}

export function FlowCanvas({ flow, onEditSubflow }: FlowCanvasProps) {
  const { t } = useTranslation();
  const wrapper = useRef<HTMLDivElement>(null);
  const [nodes, setNodes, onNodesChange] = useNodesState<AnyCanvasNode>([]);
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>([]);
  const { screenToFlowPosition, zoomIn, zoomOut, fitView, getInternalNode, deleteElements, getNodes, getEdges } = useReactFlow();
  const updateNodeInternals = useUpdateNodeInternals();
  const nodesInitialized = useNodesInitialized();
  const [menu, setMenu] = useState<MenuState | null>(null);
  const [quickAdd, setQuickAdd] = useState<{ x: number; y: number } | null>(null);

  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const typesLoaded = useNodeTypesStore((state) => state.serverTypes.length > 0);
  const addNode = useFlowStore((state) => state.addNode);
  const editable = useEditable();
  const moveNodes = useFlowStore((state) => state.moveNodes);
  const nudgeNodes = useFlowStore((state) => state.nudgeNodes);
  const removeNodes = useFlowStore((state) => state.removeNodes);
  const addConnection = useFlowStore((state) => state.addConnection);
  const removeConnections = useFlowStore((state) => state.removeConnections);
  const insertNodeOnEdge = useFlowStore((state) => state.insertNodeOnEdge);
  const spliceNodeIntoEdge = useFlowStore((state) => state.spliceNodeIntoEdge);
  const moveGroup = useFlowStore((state) => state.moveGroup);
  const ungroup = useFlowStore((state) => state.ungroup);
  const openGroup = useEditorStore((state) => state.openGroup);
  const selectedNodeIds = useEditorStore((state) => state.selectedNodeIds);
  const setSelection = useEditorStore((state) => state.setSelection);
  const openConfig = useEditorStore((state) => state.openConfig);
  const pendingSelection = useEditorStore((state) => state.pendingSelection);
  const clearPendingSelection = useEditorStore((state) => state.clearPendingSelection);

  const nodeRegistry: NodeRegistry = useMemo(
    () => Object.fromEntries(nodeTypes.map((nt) => [nt.type, nt])),
    [nodeTypes]
  );

  const flowNodes = useMemo((): AnyCanvasNode[] => {
    if (!flow) return [];
    return [...groupsToCanvasNodes(flow.groups), ...Object.values(flow.nodes || {}).map((node) => flowNodeToCanvasNode(node, nodeRegistry, flow.id, flow.connections, typesLoaded))];
  }, [flow, nodeRegistry, typesLoaded]);

  // Wires pulse briefly when flow:metrics reports that their source node
  // handled new messages.
  const metrics = useRuntimeStore((state) => (flow ? state.metrics[flow.id] : undefined));
  const lastCounts = useRef<Record<string, number>>({});
  const [pulsing, setPulsing] = useState<Record<string, number>>({});
  useEffect(() => {
    lastCounts.current = {};
    setPulsing({});
    setMenu(null);
    setQuickAdd(null);
  }, [flow?.id]);
  useEffect(() => {
    if (!metrics) return;
    const changed: string[] = [];
    for (const [nodeId, counters] of Object.entries(metrics)) {
      const previous = lastCounts.current[nodeId];
      if (previous !== undefined && counters.messages > previous) changed.push(nodeId);
      lastCounts.current[nodeId] = counters.messages;
    }
    if (changed.length === 0) return;
    const stamp = Date.now();
    setPulsing((prev) => {
      const next = { ...prev };
      for (const id of changed) next[id] = stamp;
      return next;
    });
    setTimeout(() => {
      setPulsing((prev) => Object.fromEntries(Object.entries(prev).filter(([, at]) => at > stamp)));
    }, 700);
  }, [metrics]);

  const flowEdges = useMemo(
    () =>
      flow
        ? (flow.connections || []).map((connection) => ({
            ...connectionToEdge(connection),
            className: pulsing[connection.sourceNode] ? 'gr-pulse' : undefined,
          }))
        : [],
    [flow, pulsing]
  );

  useEffect(() => {
    setNodes((current) => mergeCanvasNodes(current, flowNodes));
    setEdges(flowEdges);
  }, [flowNodes, flowEdges, setNodes, setEdges]);

  // xyflow forgets where a node's ports are when a store update lands
  // between measuring the node and taking the measurement over, and does not
  // measure again: the node's wires would stay invisible. Ask for it.
  useEffect(() => {
    const lost = nodes.filter((node) => lostPorts(node, getInternalNode(node.id))).map((node) => node.id);
    if (lost.length > 0) updateNodeInternals(lost);
  }, [nodes, getInternalNode, updateNodeInternals]);

  // A paste or duplicate asks for its new nodes to be selected.
  useEffect(() => {
    if (!pendingSelection) return;
    const wanted = new Set(pendingSelection);
    setNodes((current) => current.map((node) => ({ ...node, selected: wanted.has(node.id) })));
    clearPendingSelection();
  }, [pendingSelection, setNodes, clearPendingSelection]);

  // Search, the config node list and the library ask for nodes to be shown.
  // The canvas waits until it has drawn them, so its own first fitView does
  // not move the view away again.
  const pendingReveal = useEditorStore((state) => state.pendingReveal);
  const clearReveal = useEditorStore((state) => state.clearReveal);
  useEffect(() => {
    if (!pendingReveal || !flow || flow.id !== pendingReveal.containerId) return;
    const wanted = new Set(pendingReveal.nodeIds.filter((id) => flow.nodes[id]));
    if (wanted.size === 0) {
      clearReveal();
      return;
    }
    if (!nodesInitialized || ![...wanted].every((id) => nodes.some((node) => node.id === id))) return;
    clearReveal();
    setNodes((current) => current.map((node) => ({ ...node, selected: wanted.has(node.id) })));
    if (pendingReveal.openConfig) openConfig([...wanted][0]);
    requestAnimationFrame(() => void fitView({ nodes: [...wanted].map((id) => ({ id })), maxZoom: 1, padding: 0.4, duration: 200 }));
  }, [pendingReveal, flow, nodes, nodesInitialized, setNodes, clearReveal, openConfig, fitView]);

  // A click in the palette adds a node in the middle of what is visible.
  const pendingAdd = useEditorStore((state) => state.pendingAdd);
  const clearAdd = useEditorStore((state) => state.clearAdd);
  const requestSelection = useEditorStore((state) => state.requestSelection);
  useEffect(() => {
    const box = wrapper.current?.getBoundingClientRect();
    if (!pendingAdd || !flow || !box) return;
    clearAdd();
    const middle = screenToFlowPosition({ x: box.left + box.width / 2, y: box.top + box.height / 2 });
    const id = addNode(pendingAdd, freePosition(Object.values(flow.nodes || {}).map((node) => node.position), middle));
    if (id) requestSelection([id]);
  }, [pendingAdd, flow, clearAdd, screenToFlowPosition, addNode, requestSelection]);

  const selectAll = useCallback(() => {
    setNodes((current) => current.map((node) => ({ ...node, selected: true })));
  }, [setNodes]);

  const selectOnly = useCallback(
    (id: string) => {
      if (selectedNodeIds.includes(id)) return;
      setNodes((current) => current.map((node) => ({ ...node, selected: node.id === id })));
      setSelection([id]);
    },
    [selectedNodeIds, setNodes, setSelection]
  );

  // Canvas-local keys: arrows nudge the selection, +/- zoom, Ctrl+A selects
  // all, Delete/Backspace delete the selected nodes and wires. Delete is ours
  // rather than xyflow's (deleteKeyCode={null}) so it obeys the same guard and
  // never removes a node behind the edit tray or a dialog.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (editorKeysBlocked(event) || !flow) return;
      const mod = event.ctrlKey || event.metaKey;
      if (!mod && !event.altKey && (event.key === 'Delete' || event.key === 'Backspace')) {
        const selectedNodes = getNodes().filter((node) => node.selected);
        const selectedEdges = getEdges().filter((edge) => edge.selected);
        if (!editable || (selectedNodes.length === 0 && selectedEdges.length === 0)) return;
        event.preventDefault();
        void deleteElements({ nodes: selectedNodes, edges: selectedEdges });
        return;
      }
      if (mod && !event.shiftKey && event.key.toLowerCase() === 'a') {
        event.preventDefault();
        selectAll();
        return;
      }
      if (mod) return;
      if (event.key === '+' || event.key === '=') {
        event.preventDefault();
        void zoomIn();
        return;
      }
      if (event.key === '-') {
        event.preventDefault();
        void zoomOut();
        return;
      }
      const step = event.shiftKey ? GRID : 1;
      const delta: Record<string, [number, number]> = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] };
      const move = delta[event.key];
      if (move && editable && selectedNodeIds.length > 0) {
        event.preventDefault();
        nudgeNodes(selectedNodeIds, move[0], move[1]);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [flow, editable, selectedNodeIds, nudgeNodes, selectAll, zoomIn, zoomOut, deleteElements, getNodes, getEdges]);

  const onSelectionChange = useCallback(
    ({ nodes: selected }: OnSelectionChangeParams) => {
      setSelection(selected.map((node) => node.id).filter((id) => !isGroupCanvasId(id)));
    },
    [setSelection]
  );

  const onNodeDoubleClick = useCallback(
    (_: React.MouseEvent, node: AnyCanvasNode) => {
      if (isGroupNode(node)) openGroup(node.data.group.id);
      else if (!isPseudoNode(node.id)) openConfig(node.id);
    },
    [openConfig, openGroup]
  );

  // A dragged group frame carries its contents along: their start
  // positions are taken when the drag begins and shifted by the frame's
  // offset while it moves (xyflow only moves what is selected).
  const dragStart = useRef<{ frames: Map<string, { x: number; y: number }>; contents: Map<string, { x: number; y: number }> } | null>(null);

  const onNodeDragStart: OnNodeDrag<AnyCanvasNode> = useCallback(
    (_, node, draggedNodes) => {
      const dragged = draggedNodes && draggedNodes.length > 0 ? draggedNodes : [node];
      const frames = dragged.filter(isGroupNode);
      if (frames.length === 0 || !flow?.groups) {
        dragStart.current = null;
        return;
      }
      const draggedIds = new Set(dragged.map((n) => n.id));
      const positions = new Map(nodes.map((n) => [n.id, n.position]));
      const contents = new Map<string, { x: number; y: number }>();
      for (const frame of frames) {
        for (const id of groupContents(flow.groups, frame.data.group.id)) {
          const at = positions.get(id);
          if (at && !draggedIds.has(id)) contents.set(id, { ...at });
        }
      }
      dragStart.current = { frames: new Map(frames.map((f) => [f.id, { ...f.position }])), contents };
    },
    [flow?.groups, nodes]
  );

  const onNodeDrag: OnNodeDrag<AnyCanvasNode> = useCallback(
    (_, node, draggedNodes) => {
      const start = dragStart.current;
      if (!start) return;
      const dragged = draggedNodes && draggedNodes.length > 0 ? draggedNodes : [node];
      const frame = dragged.find((n) => start.frames.has(n.id));
      if (!frame) return;
      const origin = start.frames.get(frame.id)!;
      const dx = frame.position.x - origin.x;
      const dy = frame.position.y - origin.y;
      setNodes((current) =>
        current.map((n) => {
          const at = start.contents.get(n.id);
          return at ? { ...n, position: { x: at.x + dx, y: at.y + dy } } : n;
        })
      );
    },
    [setNodes]
  );

  const onNodeDragStop: OnNodeDrag<AnyCanvasNode> = useCallback(
    (event, node, draggedNodes) => {
      const dragged = draggedNodes && draggedNodes.length > 0 ? draggedNodes : [node];
      const start = dragStart.current;
      dragStart.current = null;
      const frames = dragged.filter(isGroupNode);
      for (const frame of frames) {
        const g = frame.data.group;
        moveGroup(g.id, frame.position.x - g.x, frame.position.y - g.y);
      }
      const moved = dragged.filter((n): n is CanvasNode => !isGroupNode(n) && !start?.contents.has(n.id));
      if (moved.length === 0) return;
      moveNodes(moved.map((n) => ({ id: n.id, position: { x: n.position.x, y: n.position.y } })));
      // An unconnected node dropped on a wire is spliced into it.
      if (moved.length === 1 && frames.length === 0 && flow && 'clientX' in event && !flow.connections.some((c) => c.sourceNode === node.id || c.targetNode === node.id)) {
        const edgeId = edgeIdAt(event.clientX, event.clientY);
        if (edgeId) spliceNodeIntoEdge(node.id, edgeId);
      }
    },
    [moveNodes, moveGroup, flow, spliceNodeIntoEdge]
  );

  const onConnect = useCallback(
    (params: Connection) => {
      if (!params.source || !params.target) return;
      addConnection({
        sourceNode: params.source,
        sourcePort: params.sourceHandle || 'output',
        targetNode: params.target,
        targetPort: params.targetHandle || 'input',
      });
    },
    [addConnection]
  );

  // Deleting a group frame removes the frame only; its nodes stay.
  const onDelete: OnDelete<AnyCanvasNode, Edge> = useCallback(
    ({ nodes: deletedNodes, edges: deletedEdges }) => {
      for (const node of deletedNodes) if (isGroupNode(node)) ungroup(node.data.group.id);
      const plain = deletedNodes.filter((node) => !isGroupNode(node));
      if (plain.length > 0) removeNodes(plain.map((node) => node.id));
      if (deletedEdges.length > 0) removeConnections(deletedEdges.map((edge) => edge.id));
    },
    [removeNodes, removeConnections, ungroup]
  );

  const onDrop = useCallback(
    (event: React.DragEvent<HTMLDivElement>) => {
      event.preventDefault();
      if (!wrapper.current || !flow) return;
      const data = event.dataTransfer.getData('application/reactflow');
      if (!data) return;
      let nodeType: string | undefined;
      try {
        nodeType = JSON.parse(data).nodeType;
      } catch {
        return;
      }
      if (!nodeType) return;
      const position = screenToFlowPosition({ x: event.clientX, y: event.clientY });
      const edgeId = edgeIdAt(event.clientX, event.clientY);
      if (edgeId && insertNodeOnEdge(nodeType, edgeId, position)) return;
      addNode(nodeType, position);
    },
    [screenToFlowPosition, flow, addNode, insertNodeOnEdge]
  );

  const onDragOver = useCallback((event: React.DragEvent<HTMLDivElement>) => {
    event.preventDefault();
    event.dataTransfer.dropEffect = 'move';
  }, []);

  const onNodeContextMenu = useCallback(
    (event: React.MouseEvent, node: AnyCanvasNode) => {
      event.preventDefault();
      if (isGroupNode(node)) {
        setMenu({ x: event.clientX, y: event.clientY, kind: 'group', id: node.data.group.id });
        return;
      }
      if (isPseudoNode(node.id)) return;
      selectOnly(node.id);
      setMenu({ x: event.clientX, y: event.clientY, kind: 'node', id: node.id });
    },
    [selectOnly]
  );

  const onSelectionContextMenu = useCallback((event: React.MouseEvent) => {
    event.preventDefault();
    setMenu({ x: event.clientX, y: event.clientY, kind: 'node' });
  }, []);

  const onEdgeContextMenu = useCallback((event: React.MouseEvent, edge: Edge) => {
    event.preventDefault();
    setMenu({ x: event.clientX, y: event.clientY, kind: 'edge', id: edge.id });
  }, []);

  const onPaneContextMenu = useCallback(
    (event: React.MouseEvent | MouseEvent) => {
      event.preventDefault();
      setMenu({ x: event.clientX, y: event.clientY, kind: 'pane', flowPosition: screenToFlowPosition({ x: event.clientX, y: event.clientY }) });
    },
    [screenToFlowPosition]
  );

  const onWrapperDoubleClick = useCallback((event: React.MouseEvent<HTMLDivElement>) => {
    if (!editable) return;
    const target = event.target as HTMLElement;
    if (!target.closest('.react-flow__pane') || target.closest('.react-flow__node, .react-flow__edge, .react-flow__controls, .react-flow__minimap')) return;
    setQuickAdd({ x: event.clientX, y: event.clientY });
  }, [editable]);

  const openSubflowId = useFlowStore((state) => state.subflow?.id ?? null);
  const inSubflow = openSubflowId !== null;
  const flowLoading = useFlowStore((state) => state.flowLoading);
  const subflows = useSubflowStore((state) => state.subflows);
  const quickAddTypes = useMemo(() => placeableTypes(nodeTypes, subflows, openSubflowId), [nodeTypes, subflows, openSubflowId]);
  const ariaLabels = useMemo(
    () => ({
      'controls.zoomIn.ariaLabel': t('canvas.zoomIn'),
      'controls.zoomOut.ariaLabel': t('canvas.zoomOut'),
      'controls.fitView.ariaLabel': t('context.fitView'),
      'minimap.ariaLabel': t('canvas.minimap'),
    }),
    [t]
  );
  const menuItems = useMemo((): ContextMenuItem[] => {
    if (!menu || !flow) return [];
    if (menu.kind === 'edge') {
      const source = flow.nodes[flow.connections.find((c) => c.id === menu.id)?.sourceNode ?? ''];
      return [
        ...(inSubflow || !source || !canShowOnDashboard(source) ? [] : [{ id: 'show-on-dashboard', label: t('context.showOnDashboard'), icon: <Gauge />, onSelect: () => void showOnDashboard({ connectionId: menu.id! }) }]),
        { id: 'delete-wire', label: t('context.deleteWire'), icon: <Unlink />, danger: true, onSelect: () => removeConnections([menu.id!]) },
      ];
    }
    if (menu.kind === 'group') {
      const groupId = menu.id!;
      return [
        { id: 'edit-group', label: t('context.editGroup'), icon: <Settings />, onSelect: () => openGroup(groupId) },
        { id: 'ungroup', label: t('context.ungroup'), icon: <UngroupIcon />, onSelect: () => ungroup(groupId) },
      ];
    }
    if (menu.kind === 'pane') {
      const at = { x: menu.x, y: menu.y };
      return [
        { id: 'add', label: t('context.addNode'), icon: <Plus />, onSelect: () => setQuickAdd(at) },
        { id: 'paste', label: t('context.paste'), icon: <ClipboardPaste />, shortcut: `${t('keys.ctrl')}+V`, disabled: !hasClipboard(), onSelect: () => pasteClipboard(menu.flowPosition) },
        { id: 'sep1', label: '', separator: true },
        { id: 'select-all', label: t('context.selectAll'), icon: <SquareDashedMousePointer />, shortcut: `${t('keys.ctrl')}+A`, onSelect: selectAll },
        { id: 'auto-layout', label: t('context.autoLayout'), icon: <LayoutGrid />, onSelect: () => autoLayoutFlow(nodeTypes) },
        { id: 'fit', label: t('context.fitView'), icon: <Maximize />, onSelect: () => void fitView({ padding: 0.3, maxZoom: 1 }) },
      ];
    }
    const ids = (selectedNodeIds.length > 0 ? selectedNodeIds : menu.id ? [menu.id] : []).filter((id) => !isPseudoNode(id));
    if (ids.length === 0) return [];
    const allDisabled = ids.length > 0 && ids.every((id) => flow.nodes[id]?.disabled);
    const items: ContextMenuItem[] = [];
    if (ids.length === 1) items.push({ id: 'configure', label: t('context.configure'), icon: <Settings />, onSelect: () => openConfig(ids[0]) });
    const instanceOf = ids.length === 1 && flow.nodes[ids[0]] ? subflowIdOf(flow.nodes[ids[0]].type) : null;
    if (instanceOf && onEditSubflow) items.push({ id: 'edit-subflow', label: t('context.editSubflow'), icon: <Boxes />, onSelect: () => onEditSubflow(instanceOf) });
    const single = ids.length === 1 ? flow.nodes[ids[0]] : undefined;
    if (!inSubflow && single && canShowOnDashboard(single)) {
      items.push({ id: 'show-on-dashboard', label: t('context.showOnDashboard'), icon: <Gauge />, onSelect: () => void showOnDashboard({ nodeId: single.id }) });
    }
    items.push(
      { id: 'duplicate', label: t('context.duplicate'), icon: <CopyPlus />, shortcut: `${t('keys.ctrl')}+D`, onSelect: () => duplicateSelection() },
      { id: 'copy', label: t('context.copy'), icon: <Copy />, shortcut: `${t('keys.ctrl')}+C`, onSelect: () => copySelection() },
      { id: 'toggle', label: allDisabled ? t('context.enable') : t('context.disable'), icon: <Power />, onSelect: toggleSelectionDisabled },
      { id: 'sep-group', label: '', separator: true },
      { id: 'group', label: t('context.group'), icon: <GroupIcon />, onSelect: () => groupSelectedNodes() },
      { id: 'create-subflow', label: t('context.createSubflow'), icon: <Boxes />, onSelect: () => void createSubflowFromSelected() },
      { id: 'save-library', label: t('context.saveLibrary'), icon: <BookMarked />, onSelect: () => void saveSelectionToLibrary() }
    );
    if (ids.length >= 2) {
      items.push(
        { id: 'sep-align', label: '', separator: true },
        { id: 'align-left', label: t('context.alignLeft'), icon: <AlignStartVertical />, onSelect: () => alignSelection('left') },
        { id: 'align-center', label: t('context.alignCenter'), icon: <AlignCenterVertical />, onSelect: () => alignSelection('centerX') },
        { id: 'align-right', label: t('context.alignRight'), icon: <AlignEndVertical />, onSelect: () => alignSelection('right') },
        { id: 'align-top', label: t('context.alignTop'), icon: <AlignStartHorizontal />, onSelect: () => alignSelection('top') },
        { id: 'align-middle', label: t('context.alignMiddle'), icon: <AlignCenterHorizontal />, onSelect: () => alignSelection('centerY') },
        { id: 'align-bottom', label: t('context.alignBottom'), icon: <AlignEndHorizontal />, onSelect: () => alignSelection('bottom') }
      );
    }
    if (ids.length >= 3) {
      items.push(
        { id: 'distribute-h', label: t('context.distributeH'), icon: <AlignHorizontalDistributeCenter />, onSelect: () => distributeSelection('horizontal') },
        { id: 'distribute-v', label: t('context.distributeV'), icon: <AlignVerticalDistributeCenter />, onSelect: () => distributeSelection('vertical') }
      );
    }
    items.push({ id: 'sep-delete', label: '', separator: true }, { id: 'delete', label: t('context.delete'), icon: <Trash2 />, shortcut: t('keys.del'), danger: true, onSelect: deleteSelection });
    return items;
  }, [menu, flow, selectedNodeIds, t, removeConnections, selectAll, nodeTypes, fitView, openConfig, openGroup, ungroup, onEditSubflow, inSubflow]);
  const publisher = useAccessStore(mayPublish);
  const allowedItems = menuItems.filter(({ id }) => (editable || VIEW_ITEMS.includes(id)) && (publisher || id !== 'show-on-dashboard'));

  if (!flow) {
    return (
      <div className="flex h-full w-full items-center justify-center bg-canvas">
        <div className="text-muted">{t(flowLoading ? 'canvas.loading' : 'canvas.selectFlow')}</div>
      </div>
    );
  }

  const isEmpty = Object.keys(flow.nodes || {}).length === 0;

  return (
    <div
      className="relative h-full w-full bg-canvas"
      ref={wrapper}
      onDrop={onDrop}
      onDragOver={onDragOver}
      onDoubleClick={onWrapperDoubleClick}
      data-testid="flow-canvas"
    >
      {isEmpty && editable && (
        <div className="pointer-events-none absolute inset-0 z-[4] flex items-center justify-center" data-testid="canvas-empty">
          <button
            className="pointer-events-auto flex items-center gap-2 rounded-lg border border-dashed border-line-strong bg-panel/70 px-6 py-4 text-sm text-muted hover:text-fg hover:bg-panel backdrop-blur-sm"
            onClick={(event) => {
              const box = event.currentTarget.getBoundingClientRect();
              setQuickAdd({ x: box.left, y: box.top });
            }}
            data-testid="canvas-add"
          >
            <Plus className="w-4 h-4" aria-hidden="true" />
            {t('quickAdd.title')}
          </button>
        </div>
      )}
      <ReactFlow<AnyCanvasNode, Edge>
        nodes={nodes}
        edges={edges}
        onNodesChange={onNodesChange}
        onEdgesChange={onEdgesChange}
        onConnect={onConnect}
        onSelectionChange={onSelectionChange}
        onNodeDoubleClick={onNodeDoubleClick}
        onNodeDragStart={onNodeDragStart}
        onNodeDrag={onNodeDrag}
        onNodeDragStop={onNodeDragStop}
        elevateNodesOnSelect={false}
        onNodeContextMenu={onNodeContextMenu}
        onSelectionContextMenu={onSelectionContextMenu}
        onEdgeContextMenu={onEdgeContextMenu}
        onPaneContextMenu={onPaneContextMenu}
        onDelete={onDelete}
        deleteKeyCode={null}
        nodesDraggable={editable}
        nodesConnectable={editable}
        nodeTypes={nodeTypeComponents}
        fitView
        fitViewOptions={{ padding: 0.5, maxZoom: 1 }}
        ariaLabelConfig={ariaLabels}
        minZoom={0.1}
        maxZoom={4}
        snapToGrid
        snapGrid={[GRID, GRID]}
        selectionOnDrag
        selectionMode={SelectionMode.Partial}
        panOnDrag={[1, 2]}
        panActivationKeyCode="Space"
        zoomOnDoubleClick={false}
        disableKeyboardA11y
        defaultEdgeOptions={{ animated: false }}
        proOptions={{ hideAttribution: true }}
      >
        <Background color="var(--grid-dot)" gap={GRID} size={1.5} />
        <Controls position="bottom-left" showInteractive={false} fitViewOptions={{ padding: 0.3, maxZoom: 1 }} />
        <MiniMap
          position="bottom-right"
          pannable
          zoomable
          nodeColor={(node) => {
            if (node.type === 'gr-group') return 'transparent';
            const data = node.data as CanvasNode['data'] | undefined;
            return data?.metadata?.color || getCategoryColor(data?.metadata?.category || 'custom').fill;
          }}
          nodeStrokeWidth={0}
          maskColor="var(--selection)"
        />
      </ReactFlow>

      {menu && allowedItems.length > 0 && <ContextMenu x={menu.x} y={menu.y} items={allowedItems} onClose={() => setMenu(null)} />}
      {quickAdd && (
        <QuickAdd
          x={quickAdd.x}
          y={quickAdd.y}
          nodeTypes={quickAddTypes}
          onPick={(type) => {
            addNode(type, screenToFlowPosition(quickAdd));
            setQuickAdd(null);
          }}
          onClose={() => setQuickAdd(null)}
        />
      )}
    </div>
  );
}
