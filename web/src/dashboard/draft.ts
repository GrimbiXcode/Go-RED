import type { CustomTile, Dashboard, DashboardSection, DashboardTile, PointState, TileSize } from '../types/generated';

/**
 * The draft of a dashboard while it is edited: pure functions on values that
 * are never changed in place. A function that has nothing to do returns the
 * draft it got, which is how a no-op stays out of the undo history.
 */

export interface Draft {
  name: string;
  sections: DashboardSection[];
}

export const draftOf = (dashboard: Dashboard): Draft => ({ name: dashboard.name, sections: dashboard.sections });

/** An id for a tile or section. crypto.randomUUID is missing on plain http. */
export const newId = (): string => Array.from(crypto.getRandomValues(new Uint8Array(12)), (byte) => byte.toString(16).padStart(2, '0')).join('');

const mapSection = (draft: Draft, id: string, change: (section: DashboardSection) => DashboardSection): Draft => ({ ...draft, sections: draft.sections.map((s) => (s.id === id ? change(s) : s)) });

const sectionOf = (draft: Draft, tileId: string) => draft.sections.find((s) => s.tiles.some((tile) => tile.id === tileId));

export const rename = (draft: Draft, name: string): Draft => (name === draft.name ? draft : { ...draft, name });

export const addSection = (draft: Draft, id = newId()): Draft => ({ ...draft, sections: [...draft.sections, { id, name: '', tiles: [] }] });

export const renameSection = (draft: Draft, id: string, name: string): Draft => (draft.sections.some((s) => s.id === id && s.name !== name) ? mapSection(draft, id, (s) => ({ ...s, name })) : draft);

export const removeSection = (draft: Draft, id: string): Draft => ({ ...draft, sections: draft.sections.filter((s) => s.id !== id) });

export function moveSection(draft: Draft, id: string, by: -1 | 1): Draft {
  const from = draft.sections.findIndex((s) => s.id === id);
  const to = from + by;
  if (from < 0 || to < 0 || to >= draft.sections.length) return draft;
  const sections = [...draft.sections];
  sections.splice(to, 0, ...sections.splice(from, 1));
  return { ...draft, sections };
}

/** What takes more room than a number gets it from the start. */
export function defaultSize(point: PointState): TileSize {
  const kind = point.definition.control?.kind;
  if (!kind && (point.kind === 'table' || point.kind === 'image')) return 'large';
  return kind === 'slider' || kind === 'select' ? 'wide' : 'small';
}

/** Adds a tile to a section; without one to the last section, which is created if there is none. */
export const addTile = (draft: Draft, sectionId: string | null, point: PointState): Draft => addTo(draft, sectionId, { id: newId(), point: point.path, size: defaultSize(point) });

/** Adds a tile with content of its own. */
export const addCustom = (draft: Draft, sectionId: string | null, custom: CustomTile): Draft => addTo(draft, sectionId, { id: newId(), point: '', size: 'wide', custom });

function addTo(draft: Draft, sectionId: string | null, tile: DashboardTile): Draft {
  const base = draft.sections.length > 0 ? draft : addSection(draft);
  const id = base.sections.some((s) => s.id === sectionId) ? sectionId! : base.sections[base.sections.length - 1].id;
  return mapSection(base, id, (s) => ({ ...s, tiles: [...s.tiles, tile] }));
}

export function patchTile(draft: Draft, tileId: string, patch: Partial<Pick<DashboardTile, 'size' | 'view' | 'first' | 'custom'>>): Draft {
  const section = sectionOf(draft, tileId);
  if (!section) return draft;
  return mapSection(draft, section.id, (s) => ({ ...s, tiles: s.tiles.map((tile) => (tile.id === tileId ? { ...tile, ...patch } : tile)) }));
}

export function removeTile(draft: Draft, tileId: string): Draft {
  const section = sectionOf(draft, tileId);
  return section ? mapSection(draft, section.id, (s) => ({ ...s, tiles: s.tiles.filter((tile) => tile.id !== tileId) })) : draft;
}

/** Moves a tile into a section, before another tile or (null) to the end. */
export function moveTile(draft: Draft, tileId: string, sectionId: string, before: string | null): Draft {
  const from = sectionOf(draft, tileId);
  const to = draft.sections.find((s) => s.id === sectionId);
  if (!from || !to || before === tileId) return draft;
  const tile = from.tiles.find((candidate) => candidate.id === tileId)!;
  if (from === to) {
    const next = from.tiles[from.tiles.indexOf(tile) + 1];
    if ((next?.id ?? null) === before) return draft;
  }
  return mapSection(removeTile(draft, tileId), sectionId, (s) => {
    const at = before === null ? -1 : s.tiles.findIndex((candidate) => candidate.id === before);
    return { ...s, tiles: at < 0 ? [...s.tiles, tile] : [...s.tiles.slice(0, at), tile, ...s.tiles.slice(at)] };
  });
}

/** Moves a tile one place, over the edge of its section into the next one. */
export function stepTile(draft: Draft, tileId: string, by: -1 | 1): Draft {
  const from = sectionOf(draft, tileId);
  if (!from) return draft;
  const index = from.tiles.findIndex((tile) => tile.id === tileId);
  if (index + by >= 0 && index + by < from.tiles.length) return moveTile(draft, tileId, from.id, from.tiles[by < 0 ? index - 1 : index + 2]?.id ?? null);
  const neighbour = draft.sections[draft.sections.indexOf(from) + by];
  return neighbour ? moveTile(draft, tileId, neighbour.id, by < 0 ? null : (neighbour.tiles[0]?.id ?? null)) : draft;
}

/** Where a tile is, for saying so. */
export function placeOf(draft: Draft, tileId: string): { section: DashboardSection; position: number } | null {
  const section = sectionOf(draft, tileId);
  return section ? { section, position: section.tiles.findIndex((tile) => tile.id === tileId) + 1 } : null;
}

/** The sections as a small screen shows them: what is marked for it comes first. */
export function firstOnSmall(sections: DashboardSection[], title: string): DashboardSection[] {
  const first = sections.flatMap((s) => s.tiles.filter((tile) => tile.first));
  if (first.length === 0) return sections;
  return [{ id: 'first', name: title, tiles: first }, ...sections.map((s) => ({ ...s, tiles: s.tiles.filter((tile) => !tile.first) }))];
}

/* Undo */

const MAX_UNDO = 200;

export interface History {
  past: Draft[];
  present: Draft;
  future: Draft[];
  /** Changes that cannot be undone any more: from before a reload, or too long ago. */
  earlier: number;
}

export const startHistory = (present: Draft, earlier = 0): History => ({ past: [], present, future: [], earlier });

export const changesOf = (history: History): number => history.earlier + history.past.length;

export function commit(history: History, next: Draft): History {
  if (next === history.present) return history;
  const past = [...history.past, history.present];
  const over = Math.max(0, past.length - MAX_UNDO);
  return { past: past.slice(over), present: next, future: [], earlier: history.earlier + over };
}

export function undo(history: History): History {
  if (history.past.length === 0) return history;
  return { ...history, past: history.past.slice(0, -1), present: history.past[history.past.length - 1], future: [history.present, ...history.future] };
}

export function redo(history: History): History {
  if (history.future.length === 0) return history;
  return { ...history, past: [...history.past, history.present], present: history.future[0], future: history.future.slice(1) };
}

/* Keeping a draft across a reload */

export interface StoredDraft extends Draft {
  /** The published revision the draft started from. */
  revision: number;
  changes: number;
}

const storageKey = (dashboardId: string) => `go-red.dashboard-draft.${dashboardId}`;

/** Drafts that could not be stored: they live as long as the page. */
const unstored = new Map<string, StoredDraft>();

export function loadDraft(dashboardId: string): StoredDraft | null {
  const kept = unstored.get(dashboardId);
  if (kept) return kept;
  try {
    const stored = JSON.parse(window.localStorage.getItem(storageKey(dashboardId)) ?? 'null') as StoredDraft | null;
    const sound = stored && typeof stored.name === 'string' && typeof stored.revision === 'number' && stored.changes > 0 && Array.isArray(stored.sections) && stored.sections.every((s) => typeof s.id === 'string' && Array.isArray(s.tiles));
    return sound ? stored : null;
  } catch {
    return null;
  }
}

/** Keeps the draft, or forgets it (null). */
export function storeDraft(dashboardId: string, draft: StoredDraft | null): void {
  unstored.delete(dashboardId);
  try {
    if (draft) window.localStorage.setItem(storageKey(dashboardId), JSON.stringify(draft));
    else window.localStorage.removeItem(storageKey(dashboardId));
  } catch {
    if (draft) unstored.set(dashboardId, draft);
  }
}
