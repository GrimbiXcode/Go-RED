import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type RefObject } from 'react';

/**
 * Dragging a tile with mouse, pen or finger. The page does not move under
 * the pointer: a line shows where the tile would go, and only letting go
 * changes the draft. That also keeps the touched element in the document,
 * without which a browser ends the gesture.
 */

export interface DropTarget {
  sectionId: string;
  /** The tile that will follow, null for the end of the section. */
  before: string | null;
  /** Where to draw the line; without `over` the whole section is marked. */
  over?: string;
  edge?: 'left' | 'right' | 'top' | 'bottom';
}

export interface Drag {
  tileId: string | null;
  target: DropTarget | null;
  ghost: RefObject<HTMLDivElement>;
  start: (tileId: string, event: ReactPointerEvent<HTMLElement>) => void;
}

/** So close to the edge of the window the page scrolls. */
const EDGE = 90;
const MAX_SPEED = 16;
/** A press that moves less than this is no drag. */
const THRESHOLD = 5;

/** Finds the place under a point of the window. */
export function targetAt(x: number, y: number): DropTarget | null {
  const element = document.elementFromPoint(x, y);
  const section = element?.closest<HTMLElement>('[data-section]');
  if (!section) return null;
  const sectionId = section.dataset.section!;
  const tile = element!.closest<HTMLElement>('[data-tile]');
  if (!tile) return { sectionId, before: null };
  const box = tile.getBoundingClientRect();
  const row = tile.parentElement!.getBoundingClientRect();
  // A tile that fills its row has nothing beside it.
  const stacked = box.width > row.width * 0.9;
  const after = stacked ? y > box.top + box.height / 2 : x > box.left + box.width / 2;
  const next = tile.nextElementSibling as HTMLElement | null;
  return { sectionId, before: after ? (next?.dataset.tile ?? null) : tile.dataset.tile!, over: tile.dataset.tile, edge: stacked ? (after ? 'bottom' : 'top') : after ? 'right' : 'left' };
}

const same = (a: DropTarget | null, b: DropTarget | null) => a?.sectionId === b?.sectionId && a?.before === b?.before && a?.over === b?.over && a?.edge === b?.edge;

export function useTileDrag(onDrop: (tileId: string, sectionId: string, before: string | null) => void): Drag {
  const [tileId, setTileId] = useState<string | null>(null);
  const [target, setTarget] = useState<DropTarget | null>(null);
  const ghost = useRef<HTMLDivElement>(null);
  const drop = useRef(onDrop);
  drop.current = onDrop;
  const cancel = useRef<(() => void) | null>(null);
  useEffect(() => () => cancel.current?.(), []);

  const start = useCallback((id: string, event: ReactPointerEvent<HTMLElement>) => {
    if (event.button > 0 || cancel.current) return;
    event.preventDefault(); // no selection
    event.currentTarget.focus();
    const { pointerId, clientX, clientY } = event;
    let x = clientX;
    let y = clientY;
    let moving = false;
    let place: DropTarget | null = null;
    let frame = 0;

    const look = () => {
      const next = targetAt(x, y);
      if (!same(next, place)) setTarget((place = next));
      if (ghost.current) ghost.current.style.transform = `translate(${x}px, ${y}px)`;
    };
    const tick = () => {
      const speed = y < EDGE ? (y - EDGE) / EDGE : y > window.innerHeight - EDGE ? (y - window.innerHeight + EDGE) / EDGE : 0;
      if (speed) window.scrollBy(0, Math.max(-1, Math.min(1, speed)) * MAX_SPEED);
      look();
      frame = requestAnimationFrame(tick);
    };
    const move = (moved: PointerEvent) => {
      if (moved.pointerId !== pointerId) return;
      x = moved.clientX;
      y = moved.clientY;
      if (!moving) {
        if (Math.hypot(x - clientX, y - clientY) < THRESHOLD) return;
        moving = true;
        setTileId(id);
        frame = requestAnimationFrame(tick);
      }
      look();
    };
    const end = () => {
      cancelAnimationFrame(frame);
      window.removeEventListener('pointermove', move);
      window.removeEventListener('pointerup', up);
      window.removeEventListener('pointercancel', gone);
      window.removeEventListener('keydown', key, true);
      cancel.current = null;
      setTileId(null);
      setTarget(null);
    };
    const up = (released: PointerEvent) => {
      if (released.pointerId !== pointerId) return;
      const result = moving ? place : null;
      end();
      if (result) drop.current(id, result.sectionId, result.before);
    };
    const gone = (lost: PointerEvent) => lost.pointerId === pointerId && end();
    const key = (pressed: KeyboardEvent) => {
      if (pressed.key !== 'Escape') return;
      pressed.preventDefault();
      pressed.stopPropagation();
      end();
    };
    cancel.current = end;
    window.addEventListener('pointermove', move);
    window.addEventListener('pointerup', up);
    window.addEventListener('pointercancel', gone);
    window.addEventListener('keydown', key, true);
  }, []);

  return { tileId, target, ghost, start };
}
