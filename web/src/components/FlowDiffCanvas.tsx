import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import {
  Background,
  Controls,
  ReactFlow,
  ReactFlowProvider,
  getViewportForBounds,
  useNodesState,
  useReactFlow,
  type Edge,
  type Node,
  type NodeProps,
  type NodeTypes,
  type Rect,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import '../styles/reactflow-overrides.css';
import { useTranslation } from 'react-i18next';
import { ChevronLeft, ChevronRight, Minus, Move, Pencil, Plus, X } from 'lucide-react';
import type { ChangeKind, FlowDiff, FlowVersion, NodeChange } from '../lib/flowDiff';
import { GRID, NODE_HEIGHT, NODE_WIDTH } from '../lib/layout';
import { missingNodeType, outputPortsFor } from '../schema/ports';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import type { FlowNode, NodeConnection, NodeRegistry } from '../types/flow';
import type { NodeMetadata, Port } from '../types/node';
import type { Group } from '../types/generated';
import { NodeIcon } from './CategoryIcon';
import { KindBadge, NodeChanges } from './DiffChange';
import { groupsToCanvasNodes, mergeCanvasNodes } from './FlowCanvas';
import { GroupNode, groupCanvasId, type GroupCanvasNode } from './GroupNode';
import { NodeHandles } from './NodeHandles';
import { NodeShell } from './NodeShell';

export interface FlowDiffCanvasProps {
  before: FlowVersion;
  after: FlowVersion;
  diff: FlowDiff;
  /** The node whose changes are shown; a new value brings it into view. */
  selected?: string | null;
  /** The selected changed node, or null (also while a wire or a group is selected). */
  onSelect?: (nodeId: string | null) => void;
}

/** One stop of "next change". Wires of an added or removed node are part of that node. */
export interface DiffStep {
  /** Canvas id: a node id, `group:<id>` or `wire:<...>`. */
  key: string;
  kind: ChangeKind;
  label: string;
  rect: Rect;
  change?: NodeChange;
}

interface DiffNodeData extends Record<string, unknown> {
  label: string;
  kind?: ChangeKind;
  metadata: NodeMetadata;
  inputs: Port[];
  outputs: Port[];
  disabled: boolean;
}
type DiffNode = Node<DiffNodeData, 'diff-node'>;
type DiffGroup = Node<{ group: Group; kind?: ChangeKind }, 'diff-group'>;
/** Where a moved node was; dx and dy lead to where it is. */
type DiffGhost = Node<{ dx: number; dy: number; of: string; always: boolean }, 'diff-ghost'>;
type DiffCanvasNode = DiffNode | DiffGroup | DiffGhost;

export interface DiffModel {
  nodes: DiffCanvasNode[];
  ghosts: DiffGhost[];
  edges: Edge[];
  steps: DiffStep[];
}

/** More old places than this are noise; then only the selected node shows its own. */
const MAX_GHOSTS = 8;
const WIRE_PREFIX = 'wire:';
const isNodeKey = (key: string) => !key.startsWith('group:') && !key.startsWith(WIRE_PREFIX);

const overlaps = (a: Rect, b: Rect) => a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;

function union(rects: Rect[]): Rect {
  const x = Math.min(...rects.map((r) => r.x));
  const y = Math.min(...rects.map((r) => r.y));
  return { x, y, width: Math.max(...rects.map((r) => r.x + r.width)) - x, height: Math.max(...rects.map((r) => r.y + r.height)) - y };
}

/** Ports by id, plus one for every id a wire uses that the node (no longer) has. */
function withPorts(ports: Port[], more: Port[], used: Iterable<string>): Port[] {
  const all = new Map(ports.map((port) => [port.id, port]));
  for (const port of more) if (!all.has(port.id)) all.set(port.id, port);
  for (const id of used) if (id && !all.has(id)) all.set(id, { id, name: '', description: '', required: false });
  return [...all.values()];
}

/** The union of both versions as canvas elements, and the changes in reading order. */
export function buildDiffModel(before: FlowVersion, after: FlowVersion, diff: FlowDiff, registry: NodeRegistry, t: (key: string) => string): DiffModel {
  const named = (label: string, kind?: ChangeKind) => (kind ? `${label}, ${t(`diff.kind.${kind}`)}` : label);
  const changes = new Map(diff.nodes.map((change) => [change.node.id, change]));
  const connections = [...after.connections, ...before.connections];
  const usedOut = new Map<string, Set<string>>();
  const usedIn = new Map<string, Set<string>>();
  const note = (map: Map<string, Set<string>>, id: string, port: string) => map.set(id, (map.get(id) ?? new Set()).add(port));
  for (const c of connections) {
    note(usedOut, c.sourceNode, c.sourcePort || '');
    note(usedIn, c.targetNode, c.targetPort || '');
  }

  const rects = new Map<string, Rect>();
  const nodes: DiffNode[] = [];
  const ghosts: DiffGhost[] = [];
  const movedCount = diff.nodes.filter((change) => change.kind === 'moved').length;
  const place = (node: FlowNode) => {
    const change = changes.get(node.id);
    const metadata = registry[node.type] || missingNodeType(node, connections);
    const label = node.name || metadata.name || node.type;
    const old = before.nodes[node.id];
    const oldOutputs = old && old !== node ? outputPortsFor(registry[old.type], old.config) : [];
    const outputs = outputPortsFor(metadata, node.config);
    const bare = metadata.inputs.length + outputs.length === 0; // NodeHandles draws one of each
    const port = (id: string): Port => ({ id, name: '', description: '', required: false });
    const width = Math.max(NODE_WIDTH - GRID, Math.round(label.length * 7.4) + 48);
    const rect = { x: node.position?.x ?? 0, y: node.position?.y ?? 0, width, height: NODE_HEIGHT };
    // What replaced a removed node often sits at the same place: keep both readable.
    if (change?.kind === 'removed') {
      for (let i = 0; i < 20 && [...rects.values()].some((other) => overlaps(rect, other)); i++) rect.y += NODE_HEIGHT + GRID;
    }
    rects.set(node.id, rect);
    nodes.push({
      id: node.id,
      type: 'diff-node',
      position: { x: rect.x, y: rect.y },
      initialWidth: width,
      initialHeight: NODE_HEIGHT,
      focusable: !!change,
      ariaRole: change ? 'button' : 'img',
      ariaLabel: named(label, change?.kind),
      data: {
        label,
        kind: change?.kind,
        metadata,
        inputs: withPorts(bare ? [port('input')] : metadata.inputs, [], usedIn.get(node.id) ?? []),
        outputs: withPorts(bare ? [port('output')] : outputs, oldOutputs, usedOut.get(node.id) ?? []),
        disabled: !!node.disabled,
      },
    });
    if (old?.position && change && change.kind !== 'removed') {
      const dx = rect.x - old.position.x;
      const dy = rect.y - old.position.y;
      if (Math.hypot(dx, dy) >= 2 * GRID) {
        ghosts.push({
          id: `ghost:${node.id}`,
          type: 'diff-ghost',
          position: old.position,
          width,
          height: NODE_HEIGHT,
          zIndex: -1,
          ariaRole: 'presentation',
          style: { pointerEvents: 'none' },
          data: { dx, dy, of: node.id, always: change.kind === 'moved' && movedCount <= MAX_GHOSTS },
        });
      }
    }
  };
  for (const node of Object.values(after.nodes)) place(node);
  for (const node of Object.values(before.nodes)) if (!after.nodes[node.id]) place(node);

  const groupChanges = new Map(diff.groups.map(({ kind, group }) => [group.id, kind]));
  const groups = groupsToCanvasNodes({ ...before.groups, ...after.groups }).map(
    (frame): DiffGroup => {
      const { group } = frame.data;
      const kind = groupChanges.get(group.id);
      return {
        ...frame,
        type: 'diff-group',
        zIndex: -2,
        focusable: !!kind,
        ariaRole: kind ? 'button' : 'img',
        ariaLabel: named(group.name || t('group.namePlaceholder'), kind),
        data: { group, kind },
      };
    }
  );

  const label = new Map(nodes.map((node) => [node.id, node.data.label]));
  const steps: DiffStep[] = diff.nodes.map((change) => ({ key: change.node.id, kind: change.kind, label: label.get(change.node.id)!, rect: rects.get(change.node.id)!, change }));
  for (const { kind, group } of diff.groups) {
    steps.push({ key: groupCanvasId(group.id), kind, label: group.name || t('group.namePlaceholder'), rect: { x: group.x, y: group.y, width: group.w, height: group.h } });
  }

  const edges = new Map<string, Edge>();
  const wire = (c: NodeConnection, kind?: 'added' | 'removed') => {
    const from = rects.get(c.sourceNode);
    const to = rects.get(c.targetNode);
    if (!from || !to) return;
    const id = `${WIRE_PREFIX}${kind ?? ''}:${[c.sourceNode, c.sourcePort, c.targetNode, c.targetPort].join('|')}`;
    if (edges.has(id)) return;
    const text = `${label.get(c.sourceNode)} → ${label.get(c.targetNode)}`;
    const own = !!kind && ![c.sourceNode, c.targetNode].some((end) => ['added', 'removed'].includes(changes.get(end)?.kind ?? ''));
    if (own) steps.push({ key: id, kind: kind!, label: text, rect: union([from, to]) });
    const color = kind === 'added' ? 'var(--ok)' : 'var(--danger)';
    edges.set(id, {
      id,
      source: c.sourceNode,
      target: c.targetNode,
      sourceHandle: c.sourcePort || undefined,
      targetHandle: c.targetPort || undefined,
      ariaLabel: named(text, kind),
      className: kind ? undefined : 'opacity-30',
      style: kind ? { stroke: color, strokeWidth: 2.5, ...(kind === 'removed' ? { strokeDasharray: '7 5', opacity: 0.8 } : {}) } : undefined,
      ...(own
        ? {
            label: kind === 'added' ? '+' : '−',
            labelStyle: { fill: kind === 'added' ? 'var(--ok-text)' : 'var(--danger-text)', fontSize: 14, fontWeight: 700 },
            labelBgStyle: { fill: kind === 'added' ? 'var(--ok-soft)' : 'var(--danger-soft)', stroke: color },
            labelBgPadding: [5, 1] as [number, number],
            labelBgBorderRadius: 9,
          }
        : {}),
    });
  };
  const added = new Set(diff.wires.added);
  for (const c of after.connections) if (!added.has(c)) wire(c);
  for (const c of diff.wires.removed) wire(c, 'removed');
  for (const c of diff.wires.added) wire(c, 'added');

  // Top to bottom, left to right; what only moved comes last.
  steps.sort((a, b) => Number(a.kind === 'moved') - Number(b.kind === 'moved') || a.rect.y - b.rect.y || a.rect.x - b.rect.x);
  return { nodes: [...groups, ...nodes], ghosts, edges: [...edges.values()], steps };
}

const MARKS = { added: Plus, removed: Minus, changed: Pencil, moved: Move };
const markClass: Record<ChangeKind, string> = {
  added: 'bg-ok-soft text-ok-text border-ok',
  removed: 'bg-danger-soft text-danger-text border-danger',
  changed: 'bg-warn-soft text-warn-text border-warn',
  moved: 'bg-sunken text-muted border-faint',
};
const outlineClass: Record<ChangeKind, string> = {
  added: 'outline outline-2 outline-ok',
  removed: 'outline-dashed outline-2 outline-danger',
  changed: 'outline outline-2 outline-warn',
  moved: 'outline outline-1 outline-faint',
};
const selectedClass = 'shadow-[0_0_0_9px_var(--selection)]';

function Mark({ kind, className = '' }: { kind: ChangeKind; className?: string }) {
  const Icon = MARKS[kind];
  return (
    <span className={`w-[18px] h-[18px] shrink-0 inline-flex items-center justify-center rounded-full border ${markClass[kind]} ${className}`} data-testid="diff-mark" data-kind={kind}>
      <Icon className={kind === 'added' || kind === 'removed' ? 'w-3 h-3' : 'w-2.5 h-2.5'} strokeWidth={3} aria-hidden="true" />
    </span>
  );
}

function DiffNodeView({ data, selected }: NodeProps<DiffNode>) {
  const { kind, metadata } = data;
  return (
    <div className={`relative rounded-gr-node outline-offset-2 ${kind ? `cursor-pointer ${outlineClass[kind]}` : ''} ${selected ? selectedClass : ''}`} data-testid="diff-canvas-node" data-kind={kind ?? 'same'}>
      <div className={!kind ? 'opacity-30' : kind === 'removed' ? 'opacity-50' : ''}>
        <NodeShell
          category={metadata.category}
          label={data.label}
          icon={<NodeIcon icon={metadata.icon} category={metadata.category} className="w-4 h-4 shrink-0" />}
          color={metadata.color}
          disabled={data.disabled}
          title={metadata.name}
        >
          <NodeHandles inputPorts={data.inputs} outputPorts={data.outputs} />
        </NodeShell>
      </div>
      {kind && <Mark kind={kind} className="absolute -top-3 -left-3" />}
    </div>
  );
}

function DiffGroupView({ data, selected, ...props }: NodeProps<DiffGroup>) {
  const { kind } = data;
  return (
    <div className={`relative h-full w-full rounded-md ${kind ? `cursor-pointer ${outlineClass[kind]}` : 'opacity-40'} ${selected ? selectedClass : ''}`}>
      <div className={`h-full ${kind === 'removed' ? 'opacity-60' : ''}`}>
        <GroupNode {...(props as unknown as NodeProps<GroupCanvasNode>)} selected={false} data={data} />
      </div>
      {kind && <Mark kind={kind} className="absolute -top-2.5 -left-2.5" />}
    </div>
  );
}

function DiffGhostView({ data, width = 0, height = 0 }: NodeProps<DiffGhost>) {
  return (
    <div className="relative h-full w-full" data-testid="diff-ghost">
      <svg className="absolute inset-0 overflow-visible text-faint" width={width} height={height} aria-hidden="true">
        <line x1={width / 2} y1={height / 2} x2={width / 2 + data.dx} y2={height / 2 + data.dy} stroke="currentColor" strokeWidth={1} />
      </svg>
      <div className="absolute inset-0 rounded-gr-node border border-dashed border-faint bg-canvas" />
    </div>
  );
}

const canvasTypes: NodeTypes = { 'diff-node': DiffNodeView, 'diff-group': DiffGroupView, 'diff-ghost': DiffGhostView };

const MIN_ZOOM = 0.1;
/** From this width on the changes of the selected node stand beside the canvas, below it they sit under it. */
const SIDE_PANEL_WIDTH = 640;
const LEGEND_WIDTH = 480;

function DiffCanvas({ before, after, diff, selected, onSelect }: FlowDiffCanvasProps) {
  const { t } = useTranslation();
  const flowId = useId();
  const root = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLDivElement>(null);
  const { setViewport, getViewport } = useReactFlow();
  const nodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const model = useMemo(() => buildDiffModel(before, after, diff, Object.fromEntries(nodeTypes.map((type) => [type.type, type])), t), [before, after, diff, nodeTypes, t]);
  const { steps } = model;

  const [size, setSize] = useState({ width: 0, height: 0 });
  useLayoutEffect(() => {
    const element = root.current!;
    const measure = () => setSize((old) => (old.width === element.clientWidth && old.height === element.clientHeight ? old : { width: element.clientWidth, height: element.clientHeight }));
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // A new object for every jump, so "next" with a single change goes back to it.
  const [focus, setFocus] = useState<{ key: string } | null>(null);
  const index = focus ? steps.findIndex((step) => step.key === focus.key) : -1;
  const current = index >= 0 ? steps[index] : undefined;
  /** What the view follows until the user moves it. */
  const follow = useRef<'changes' | 'center' | 'visible' | 'free'>('changes');

  const pick = (key: string | null, how: 'center' | 'visible' | 'free') => {
    follow.current = how;
    setFocus(key === null ? null : { key });
    onSelect?.(key !== null && isNodeKey(key) ? key : null);
  };
  const step = (by: number) => pick(steps[index < 0 ? (by > 0 ? 0 : steps.length - 1) : (index + by + steps.length) % steps.length].key, 'center');
  const pickOnCanvas = (id: string) => {
    if (steps.some((s) => s.key === id)) pick(id, 'visible');
    else if (focus) pick(null, 'free');
  };

  useEffect(() => {
    if (selected === undefined) return;
    setFocus((old) => {
      if (selected === null) return old && isNodeKey(old.key) ? null : old;
      if (old?.key === selected) return old;
      follow.current = 'center';
      return { key: selected };
    });
  }, [selected]);

  const [ready, setReady] = useState(false);
  const signature = steps.map((s) => s.key).join('\n');
  const drawn = useRef('');
  const details = current?.change && current.change.properties.length > 0 ? current.change : undefined;
  const panelOpen = !!details;
  useLayoutEffect(() => {
    const width = canvas.current?.clientWidth ?? 0;
    const height = canvas.current?.clientHeight ?? 0;
    if (!ready || width === 0 || height === 0) return;
    if (drawn.current !== signature) {
      drawn.current = signature;
      if (!current) follow.current = 'changes'; // another comparison
    }
    if (follow.current === 'free') return;
    if (follow.current === 'changes' || !current) {
      const rects = steps.length > 0 ? steps.map((s) => s.rect) : model.nodes.map((n) => ({ ...n.position, width: n.width ?? n.initialWidth ?? 0, height: n.height ?? n.initialHeight ?? 0 }));
      if (rects.length > 0) void setViewport(getViewportForBounds(union(rects), width, height, MIN_ZOOM, 1, 0.12));
      return;
    }
    const { rect } = current;
    const view = getViewport();
    const left = rect.x * view.zoom + view.x;
    const top = rect.y * view.zoom + view.y;
    const inView = left >= 0 && top >= 0 && left + rect.width * view.zoom <= width && top + rect.height * view.zoom <= height;
    if (follow.current === 'visible' && inView) return;
    // As close as it was, but readable; a long wire or a large group whole.
    const zoom = Math.min(Math.max(view.zoom, 0.8), Math.max(MIN_ZOOM, Math.min((width * 0.9) / rect.width, (height * 0.8) / rect.height)));
    const still = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    void setViewport(
      { x: width / 2 - (rect.x + rect.width / 2) * zoom, y: height / 2 - (rect.y + rect.height / 2) * zoom, zoom },
      still ? undefined : { duration: 200 }
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `current` follows from focus and steps
  }, [ready, focus, size, signature, panelOpen, model, setViewport, getViewport]);

  const [nodes, setNodes, onNodesChange] = useNodesState<DiffCanvasNode>(model.nodes);
  useEffect(() => setNodes((old) => mergeCanvasNodes(old, model.nodes)), [model, setNodes]);
  const shownNodes = useMemo(() => {
    const ghosts = model.ghosts.filter((ghost) => ghost.data.always || ghost.data.of === current?.key);
    return [...ghosts, ...nodes.map((node) => (node.id === current?.key ? { ...node, selected: true, zIndex: node.type === 'diff-group' ? -2 : 1 } : node))];
  }, [nodes, model, current?.key]);
  const shownEdges = useMemo(
    () => model.edges.map((edge) => (edge.id === current?.key ? { ...edge, style: { ...edge.style, strokeWidth: 5, opacity: 1 } } : edge)),
    [model, current?.key]
  );

  const onKeyDown = useCallback((event: KeyboardEvent) => {
    // The editor behind the comparison listens on the window; only Escape is for others.
    if (event.key !== 'Escape') event.stopPropagation();
    if (event.key !== 'Enter' && event.key !== ' ') return;
    const target = event.target as HTMLElement;
    if (!target.classList.contains('react-flow__node')) return;
    event.preventDefault();
    target.click();
  }, []);

  const kinds = (['added', 'removed', 'changed', 'moved'] as const).filter((kind) => steps.some((s) => s.kind === kind));
  const ariaLabels = useMemo(
    () => ({
      'controls.zoomIn.ariaLabel': t('canvas.zoomIn'),
      'controls.zoomOut.ariaLabel': t('canvas.zoomOut'),
      'controls.fitView.ariaLabel': t('context.fitView'),
    }),
    [t]
  );
  const free = () => {
    follow.current = 'free';
  };
  const navButton = 'p-1.5 rounded text-muted hover:text-fg hover:bg-surface';
  const side = size.width >= SIDE_PANEL_WIDTH;

  return (
    <div ref={root} className="h-full min-h-[320px] w-full flex flex-col bg-panel" onKeyDown={onKeyDown} data-testid="flow-diff-canvas">
      {steps.length > 0 && (
        <div className="flex items-center justify-between gap-2 px-3 py-1 border-b border-line text-xs text-muted">
          <ul className="flex items-center gap-3 min-w-0">
            {kinds.map((kind) => (
              <li key={kind} className="flex items-center gap-1.5" title={t(`diff.kind.${kind}`)}>
                <Mark kind={kind} />
                <span className={size.width < LEGEND_WIDTH ? 'sr-only' : ''}>{t(`diff.kind.${kind}`)}</span>
              </li>
            ))}
          </ul>
          <div className="flex items-center gap-1 shrink-0">
            <button className={navButton} onClick={() => step(-1)} aria-label={t('diff.previous')} title={t('diff.previous')}>
              <ChevronLeft className="w-4 h-4" aria-hidden="true" />
            </button>
            <span className="tabular-nums min-w-[3rem] text-center" aria-live="polite">
              <span data-testid="diff-counter">
                {index < 0 ? '–' : index + 1} / {steps.length}
              </span>
              {current && <span className="sr-only">{`${current.label}, ${t(`diff.kind.${current.kind}`)}`}</span>}
            </span>
            <button className={navButton} onClick={() => step(1)} aria-label={t('diff.next')} title={t('diff.next')}>
              <ChevronRight className="w-4 h-4" aria-hidden="true" />
            </button>
          </div>
        </div>
      )}
      <div className={`flex-1 min-h-0 flex ${side ? '' : 'flex-col'}`}>
        <div ref={canvas} className="relative flex-1 min-w-0 min-h-0 bg-canvas">
          <div className="absolute inset-0">
            <ReactFlow<DiffCanvasNode, Edge>
              id={flowId}
              nodes={shownNodes}
              edges={shownEdges}
              nodeTypes={canvasTypes}
              onNodesChange={onNodesChange}
              onInit={() => setReady(true)}
              onNodeClick={(_, node) => pickOnCanvas(node.id)}
              onEdgeClick={(_, edge) => pickOnCanvas(edge.id)}
              onPaneClick={() => focus && pick(null, 'free')}
              onMoveStart={(event) => event && free()}
              nodesDraggable={false}
              nodesConnectable={false}
              nodesFocusable={false}
              edgesFocusable={false}
              elementsSelectable={false}
              elevateNodesOnSelect={false}
              deleteKeyCode={null}
              selectionKeyCode={null}
              multiSelectionKeyCode={null}
              panActivationKeyCode={null}
              zoomActivationKeyCode={null}
              zoomOnDoubleClick={false}
              disableKeyboardA11y
              ariaLabelConfig={ariaLabels}
              minZoom={MIN_ZOOM}
              maxZoom={4}
              proOptions={{ hideAttribution: true }}
            >
              <Background color="var(--grid-dot)" gap={GRID} size={1.5} />
              <Controls className="[&_button]:!border-line" position="bottom-left" orientation="horizontal" showInteractive={false} fitViewOptions={{ padding: 0.12, maxZoom: 1 }} onZoomIn={free} onZoomOut={free} onFitView={free} />
            </ReactFlow>
          </div>
        </div>
        {current && details && (
          <section className={`shrink-0 overflow-y-auto px-3 py-2 ${side ? 'w-72 border-l' : 'max-h-[45%] border-t'} border-line`} aria-label={current.label} data-testid="diff-selection">
            <div className="flex items-center gap-2 text-xs">
              <KindBadge kind={current.kind} />
              <span className="flex-1 min-w-0 truncate font-medium text-fg" title={current.label}>
                {current.label}
              </span>
              <button className="text-faint hover:text-muted" onClick={() => pick(null, 'free')} aria-label={t('common.close')}>
                <X className="w-4 h-4" aria-hidden="true" />
              </button>
            </div>
            <NodeChanges node={details.node} properties={details.properties} />
          </section>
        )}
      </div>
    </div>
  );
}

/**
 * Two versions of a flow drawn over each other, read-only: what was added,
 * removed, changed or moved stands out, the rest is faded.
 */
export function FlowDiffCanvas(props: FlowDiffCanvasProps) {
  return (
    <ReactFlowProvider>
      <DiffCanvas {...props} />
    </ReactFlowProvider>
  );
}
