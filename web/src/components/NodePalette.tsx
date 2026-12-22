import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronDown, ChevronRight, Pencil, Plus, Search, Trash2 } from 'lucide-react';
import type { NodeMetadata } from '../types/node';
import { NodeIcon } from './CategoryIcon';
import { getCategoryColor, nodeTypeStyle, sortCategories } from '../utils/nodeCategories';
import { useNodeTypesStore } from '../store/nodeTypesStore';
import { useFlowStore } from '../store/flowStore';
import { useSubflowStore } from '../store/subflowStore';
import { useEditorStore } from '../store/editorStore';
import { placeableTypes, subflowIdOf } from '../lib/subflows';

const COLLAPSED_KEY = 'go-red.palette.collapsed';

export function getCategories(nodeTypes: NodeMetadata[]): string[] {
  const categories = new Set<string>();
  nodeTypes.forEach((node) => categories.add(node.category));
  return sortCategories(Array.from(categories));
}

export function groupByCategory(nodeTypes: NodeMetadata[]): Record<string, NodeMetadata[]> {
  const grouped: Record<string, NodeMetadata[]> = {};
  getCategories(nodeTypes).forEach((category) => {
    grouped[category] = [];
  });
  nodeTypes.forEach((node) => {
    if (grouped[node.category]) grouped[node.category].push(node);
  });
  return grouped;
}

/** 0 for an exact name or type, up to 3 for a match in the description or a tag only. */
function matchRank(node: NodeMetadata, needle: string): number {
  const names = [node.name.toLowerCase(), node.type.toLowerCase()];
  if (names.includes(needle)) return 0;
  if (names.some((name) => name.startsWith(needle))) return 1;
  return names.some((name) => name.includes(needle)) ? 2 : 3;
}

/** Filters node types by name, type, description or tag; matches in the name come first. */
export function filterNodeTypes(nodeTypes: NodeMetadata[], query: string): NodeMetadata[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return nodeTypes;
  return nodeTypes
    .filter(
      (node) =>
        node.name.toLowerCase().includes(needle) ||
        node.description?.toLowerCase().includes(needle) ||
        node.type.toLowerCase().includes(needle) ||
        node.tags?.some((tag) => tag.toLowerCase().includes(needle))
    )
    .sort((a, b) => matchRank(a, needle) - matchRank(b, needle));
}

function readCollapsed(): Set<string> {
  try {
    const raw = window.localStorage.getItem(COLLAPSED_KEY);
    const parsed: unknown = raw ? JSON.parse(raw) : [];
    return new Set(Array.isArray(parsed) ? parsed.filter((item): item is string => typeof item === 'string') : []);
  } catch {
    return new Set();
  }
}

function writeCollapsed(collapsed: Set<string>): void {
  try {
    window.localStorage.setItem(COLLAPSED_KEY, JSON.stringify(Array.from(collapsed)));
  } catch {
    // Not remembered, still applied for this session.
  }
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable;
}

/** What the palette can do with subflows; FlowEditor wires it to the router and the stores. */
export interface SubflowActions {
  onCreate: () => void;
  onEdit: (subflowId: string) => void;
  onDelete: (subflowId: string) => void;
}

/**
 * A palette row is a miniature of the node: icon well in the category color
 * plus the label. A click (or Enter) adds the node to the visible part of
 * the canvas, dragging puts it where it is dropped.
 */
function NodePaletteItem({ node, subflowActions }: { node: NodeMetadata; subflowActions?: SubflowActions }) {
  const { t } = useTranslation();
  const subflowId = subflowIdOf(node.type);
  const handleDragStart = useCallback(
    (event: React.DragEvent<HTMLDivElement>) => {
      event.dataTransfer.setData('application/reactflow', JSON.stringify({ nodeType: node.type }));
      event.dataTransfer.effectAllowed = 'move';
    },
    [node.type]
  );

  const requestAdd = useEditorStore((state) => state.requestAdd);

  return (
    <div
      className="flex items-center h-7 rounded-md border border-line bg-panel shadow-panel hover:border-line-strong hover:shadow-float cursor-grab active:cursor-grabbing overflow-hidden"
      draggable
      onDragStart={handleDragStart}
      title={node.description || node.name}
      data-testid={`palette-node-${node.type}`}
    >
      {/* Not a <button>: Firefox cannot drag from one. */}
      <div
        role="button"
        tabIndex={0}
        className="flex items-center flex-1 min-w-0 h-full rounded-md focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent"
        onClick={() => requestAdd(node.type)}
        onKeyDown={(event) => {
          if (event.key !== 'Enter' && event.key !== ' ') return;
          event.preventDefault();
          requestAdd(node.type);
        }}
      >
        <span className="flex items-center justify-center w-7 h-full shrink-0" style={nodeTypeStyle(node.category, node.color)}>
          <NodeIcon icon={node.icon} category={node.category} className="w-3.5 h-3.5" />
        </span>
        <span className="px-2 text-xs text-fg truncate flex-1">{node.name}</span>
      </div>
      {subflowId && subflowActions && (
        <span className="flex items-center pr-1 gap-0.5">
          <button
            className="p-0.5 rounded text-faint hover:text-fg hover:bg-surface"
            onClick={() => subflowActions.onEdit(subflowId)}
            title={t('palette.editSubflow', { name: node.name })}
            aria-label={t('palette.editSubflow', { name: node.name })}
            data-testid={`palette-edit-${subflowId}`}
          >
            <Pencil className="w-3 h-3" aria-hidden="true" />
          </button>
          <button
            className="p-0.5 rounded text-faint hover:text-danger-text hover:bg-surface"
            onClick={() => subflowActions.onDelete(subflowId)}
            title={t('palette.deleteSubflow', { name: node.name })}
            aria-label={t('palette.deleteSubflow', { name: node.name })}
            data-testid={`palette-delete-${subflowId}`}
          >
            <Trash2 className="w-3 h-3" aria-hidden="true" />
          </button>
        </span>
      )}
    </div>
  );
}

interface CategorySectionProps {
  category: string;
  nodes: NodeMetadata[];
  isExpanded: boolean;
  onToggle: () => void;
  subflowActions?: SubflowActions;
}

function CategorySection({ category, nodes, isExpanded, onToggle, subflowActions }: CategorySectionProps) {
  const color = getCategoryColor(category);
  const Chevron = isExpanded ? ChevronDown : ChevronRight;

  return (
    <div className="mb-2">
      <button
        className="flex items-center w-full gap-2 px-1 py-1 rounded text-xs font-medium text-fg hover:bg-surface"
        onClick={onToggle}
        aria-expanded={isExpanded}
      >
        <span className="w-2.5 h-2.5 rounded-sm shrink-0" style={{ background: color.fill }} aria-hidden="true" />
        <span className="capitalize">{category}</span>
        <span className="text-2xs text-faint ml-auto">{nodes.length}</span>
        <Chevron className="w-3.5 h-3.5 text-faint" aria-hidden="true" />
      </button>

      {isExpanded && (
        <div className="mt-1 space-y-1 pl-1">
          {nodes.map((node) => (
            <NodePaletteItem key={node.id} node={node} subflowActions={subflowActions} />
          ))}
        </div>
      )}
    </div>
  );
}

export interface NodePaletteProps {
  /** Overrides the store (for tests and the style guide). */
  nodeTypes?: NodeMetadata[];
  loading?: boolean;
  /** Enables the subflow buttons (new, edit, delete). */
  subflowActions?: SubflowActions;
}

/**
 * Node palette: categories with a color chip, all open unless the user
 * collapsed them (remembered per browser), rows as mini nodes, and a
 * search box that "/" focuses from anywhere in the editor.
 */
export function NodePalette(props: NodePaletteProps) {
  const { t } = useTranslation();
  const storeNodeTypes = useNodeTypesStore((state) => state.nodeTypes);
  const storeLoading = useNodeTypesStore((state) => state.loading);
  const allNodeTypes = props.nodeTypes ?? storeNodeTypes;
  const openSubflowId = useFlowStore((state) => state.subflow?.id ?? null);
  const subflows = useSubflowStore((state) => state.subflows);
  const nodeTypes = useMemo(() => placeableTypes(allNodeTypes, subflows, openSubflowId), [allNodeTypes, subflows, openSubflowId]);
  const subflowActions = props.subflowActions;
  const loading = props.loading ?? storeLoading;

  const [collapsed, setCollapsed] = useState<Set<string>>(() => readCollapsed());
  const [searchQuery, setSearchQuery] = useState('');
  const searchRef = useRef<HTMLInputElement>(null);

  const filteredNodeTypes = useMemo(() => filterNodeTypes(nodeTypes, searchQuery), [nodeTypes, searchQuery]);
  const filteredGroupedNodes = useMemo(() => groupByCategory(filteredNodeTypes), [filteredNodeTypes]);
  const filteredCategories = useMemo(() => getCategories(filteredNodeTypes), [filteredNodeTypes]);
  const searching = searchQuery.trim().length > 0;

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const mod = event.ctrlKey || event.metaKey;
      const slash = event.key === '/' && !mod && !event.altKey && !isEditableTarget(event.target);
      const find = mod && !event.shiftKey && !event.altKey && event.key.toLowerCase() === 'f';
      if (!slash && !find) return;
      event.preventDefault();
      searchRef.current?.focus();
      searchRef.current?.select();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const toggleCategory = useCallback((category: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(category)) next.delete(category);
      else next.add(category);
      writeCollapsed(next);
      return next;
    });
  }, []);

  if (loading && nodeTypes.length === 0) {
    return (
      <div className="p-4">
        <div className="text-sm text-muted">{t('palette.loading')}</div>
      </div>
    );
  }

  return (
    <div className="p-2 h-full text-xs flex flex-col" data-testid="node-palette">
      <div className="relative mb-3">
        <Search className="absolute left-2 top-1/2 -translate-y-1/2 w-3.5 h-3.5 text-faint pointer-events-none" aria-hidden="true" />
        <input
          ref={searchRef}
          type="search"
          className="w-full pl-7 pr-8 py-1.5 text-xs border border-line rounded-md bg-panel text-fg placeholder:text-faint focus:outline-none focus:ring-2 focus:ring-accent focus:border-transparent"
          placeholder={t('palette.search')}
          aria-label={t('palette.search')}
          value={searchQuery}
          onChange={(event) => setSearchQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              setSearchQuery('');
              (event.target as HTMLInputElement).blur();
            }
          }}
        />
        {!searching && (
          <kbd className="absolute right-2 top-1/2 -translate-y-1/2 px-1 rounded border border-line text-2xs text-faint font-mono" aria-hidden="true">
            /
          </kbd>
        )}
      </div>

      {filteredCategories.length === 0 ? (
        <div className="text-xs text-muted p-2">{searching ? t('palette.noMatch') : t('palette.noNodes')}</div>
      ) : (
        <div className="flex-1 overflow-y-auto">
          {filteredCategories.map((category) => (
            <CategorySection
              key={category}
              category={category}
              nodes={filteredGroupedNodes[category] || []}
              isExpanded={searching || !collapsed.has(category)}
              onToggle={() => toggleCategory(category)}
              subflowActions={subflowActions}
            />
          ))}
        </div>
      )}

      {subflowActions && (
        <div className="mt-2 pt-2 border-t border-line">
          <button
            className="w-full flex items-center justify-center gap-1 px-2 py-1 rounded-md border border-dashed border-line-strong text-xs text-muted hover:text-fg hover:bg-surface"
            onClick={subflowActions.onCreate}
            data-testid="palette-new-subflow"
          >
            <Plus className="w-3.5 h-3.5" aria-hidden="true" />
            {t('palette.newSubflow')}
          </button>
        </div>
      )}
    </div>
  );
}
