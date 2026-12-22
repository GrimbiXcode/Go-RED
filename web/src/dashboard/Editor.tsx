import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ArrowDown, ArrowUp, GripVertical, Pencil, Plus, Redo2, Smartphone, Trash2, Undo2, X } from 'lucide-react';
import type { Dashboard, DashboardSection, DashboardTile, PointState, TileSize, TileView } from '../types/generated';
import { fetchDashboard, fetchPoints, publishDashboard, RequestError } from './api';
import { Dialog } from './Dialog';
import { pointsOf } from './condition';
import { CustomDialog } from './CustomDialog';
import { useAsk } from './controls';
import { CustomTile } from './CustomTile';
import {
  addCustom,
  addSection,
  addTile,
  changesOf,
  commit,
  draftOf,
  loadDraft,
  moveSection,
  moveTile,
  patchTile,
  placeOf,
  redo,
  removeSection,
  removeTile,
  rename,
  renameSection,
  startHistory,
  stepTile,
  storeDraft,
  undo,
  type Draft,
} from './draft';
import { useLiveStore } from './live';
import { MoreDialog } from './MoreDialog';
import { PointPicker } from './PointPicker';
import { Tile } from './Tile';
import { useTileDrag, type Drag } from './tileDrag';
import { viewOf, viewsFor } from './views';

/**
 * Editing a dashboard in the page itself, with its real values. The draft
 * lives in this browser until it is published as a whole; the server refuses
 * it when somebody else published in the meantime.
 */

export interface EditorProps {
  id: string;
  published: Dashboard;
  now: number;
  online: boolean;
  /** Start with the choice of a tile. */
  adding?: boolean;
  /** The draft, if there is one, is kept. */
  onClose: () => void;
}

const SIZES: TileSize[] = ['small', 'wide', 'large'];
export const POLL_MS = 2000;

/** All points of the server: the live connection only carries those of the published dashboard. */
function useAllPoints(online: boolean): PointState[] | null {
  const [points, setPoints] = useState<PointState[] | null>(null);
  useEffect(() => {
    if (!online) return;
    let active = true;
    let busy = false;
    const poll = () => {
      if (busy || document.visibilityState === 'hidden') return;
      busy = true;
      fetchPoints()
        .then((list) => active && setPoints(list))
        .catch(() => undefined) // The next round tries again.
        .finally(() => (busy = false));
    };
    poll();
    const timer = setInterval(poll, POLL_MS);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [online]);
  return points;
}

/** Stands in for a point that nobody writes or has defined. */
const unknownPoint = (path: string): PointState => ({
  path,
  name: path.slice(path.lastIndexOf('/') + 1),
  kind: 'auto',
  value: null,
  staleAfter: 0,
  level: 'normal',
  active: false,
  defined: false,
  definition: { path, kind: 'auto', limits: {} },
});

/** A text that becomes one change when it is left, not one per letter. */
function NameField({ value, label, placeholder, onChange, className }: { value: string; label: string; placeholder?: string; onChange: (value: string) => void; className?: string }) {
  const [text, setText] = useState(value);
  useEffect(() => setText(value), [value]);
  const done = () => text.trim() !== value && onChange(text.trim());
  return (
    <input
      type="text"
      className={`db-field ${className ?? ''}`}
      aria-label={label}
      placeholder={placeholder}
      maxLength={120}
      value={text}
      onChange={(event) => setText(event.target.value)}
      onBlur={done}
      onKeyDown={(event) => {
        if (event.key === 'Enter') event.currentTarget.blur();
        if (event.key === 'Escape') setText(value);
      }}
    />
  );
}

const typing = (target: EventTarget | null) => target instanceof HTMLElement && (target.isContentEditable || target.matches('textarea, input:not([type=checkbox], [type=range], [type=button])'));

export function Editor({ id, published, now, online, adding = false, onClose }: EditorProps) {
  const { t } = useTranslation();
  const [initial] = useState(() => loadDraft(id));
  const [history, setHistory] = useState(() => (initial ? startHistory({ name: initial.name, sections: initial.sections }, initial.changes) : startHistory(draftOf(published))));
  /** The published revision the draft is based on. */
  const [base, setBase] = useState(initial?.revision ?? published.revision);
  const [picker, setPicker] = useState<{ sectionId: string | null } | null>(adding ? { sectionId: null } : null);
  /** The custom tile being written: a new one for a section, or one that is there. */
  const [writing, setWriting] = useState<{ sectionId: string | null; tile?: DashboardTile } | null>(null);
  const [more, setMore] = useState(false);
  const [asking, setAsking] = useState(false);
  const discard = useAsk<true>();
  const { drop } = discard;
  const [publishing, setPublishing] = useState(false);
  const [error, setError] = useState<'forbidden' | 'invalid' | 'failed' | 'gone' | null>(null);
  const [said, setSaid] = useState('');
  /** Selectors for what gets the focus after the next change; the first match counts. */
  const focusNext = useRef<string[]>([]);
  const draft = history.present;
  const changes = changesOf(history);

  const change = useCallback((next: (draft: Draft) => Draft) => {
    setHistory((current) => commit(current, next(current.present)));
    setError(null);
    drop();
  }, [drop]);

  // Nothing to lose yet: follow what was published.
  useEffect(() => {
    if (changes === 0 && base !== published.revision) {
      setHistory(startHistory(draftOf(published)));
      setBase(published.revision);
    }
  }, [changes, base, published]);
  useEffect(() => {
    storeDraft(id, changes > 0 ? { ...draft, revision: base, changes } : null);
  }, [id, draft, base, changes]);

  const conflict = !publishing && changes > 0 && published.revision !== base;

  const livePoints = useLiveStore((state) => state.points);
  const polled = useAllPoints(online);
  const allPoints = useMemo(() => polled?.map((point) => livePoints[point.path] ?? point) ?? null, [polled, livePoints]);
  const points = useMemo(() => ({ ...Object.fromEntries((polled ?? []).map((point) => [point.path, point])), ...livePoints }), [polled, livePoints]);
  const pointOf = (path: string): PointState => points[path] ?? unknownPoint(path);
  const nameOf = (tile: DashboardTile): string => (tile.custom ? tile.custom.name || t('dashboard.customTile') : pointOf(tile.point).name);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!(event.ctrlKey || event.metaKey) || event.altKey || typing(event.target)) return;
      const key = event.key.toLowerCase();
      if (key !== 'z' && key !== 'y') return;
      event.preventDefault();
      setHistory(key === 'y' || event.shiftKey ? redo : undo);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  // A moved tile may be a new element: give the focus back.
  useEffect(() => {
    const element = focusNext.current.map((selector) => document.querySelector<HTMLElement>(selector)).find(Boolean);
    focusNext.current = [];
    element?.focus();
  }, [draft]);

  const say = (next: Draft, tile: DashboardTile) => {
    const place = placeOf(next, tile.id);
    if (place) setSaid(t('dashboard.edit.moved', { name: nameOf(tile), position: place.position, count: place.section.tiles.length, section: place.section.name || t('dashboard.edit.unnamed') }));
  };
  const place = (tile: DashboardTile, next: Draft) => {
    if (next === draft) return;
    focusNext.current = [`[data-handle="${tile.id}"]`];
    change(() => next);
    say(next, tile);
  };
  const drag = useTileDrag((tileId, sectionId, before) => {
    const tile = draft.sections.flatMap((s) => s.tiles).find((candidate) => candidate.id === tileId);
    if (tile) place(tile, moveTile(draft, tileId, sectionId, before));
  });

  /** Leaves without a draft. */
  const leave = () => {
    storeDraft(id, null);
    onClose();
  };

  const publish = async (revision: number) => {
    setAsking(false);
    setPublishing(true);
    setError(null);
    try {
      const result = await publishDashboard(id, { name: draft.name, revision, sections: draft.sections });
      // Show it at once; the snapshot of the server follows.
      useLiveStore.setState((state) => ((state.dashboard?.revision ?? 0) > result.revision ? {} : { dashboard: result, points: { ...points, ...state.points } }));
      leave();
    } catch (reason) {
      const status = reason instanceof RequestError ? reason.status : 0;
      if (status === 409) {
        try {
          const current = await fetchDashboard(id);
          useLiveStore.setState((state) => ((state.dashboard?.revision ?? 0) >= current.revision ? {} : { dashboard: current }));
          setAsking(true);
        } catch {
          setError('failed');
        }
      } else setError(status === 401 || status === 403 ? 'forbidden' : status === 400 ? 'invalid' : status === 404 ? 'gone' : 'failed');
      setPublishing(false);
    }
  };

  const shownPoints = useMemo(() => new Set(draft.sections.flatMap((s) => s.tiles.flatMap(pointsOf))), [draft]);

  return (
    <div className="db-edit" data-testid="dashboard-editor">
      <div className="db-bar" role="toolbar" aria-label={t('dashboard.edit.toolbar')}>
        <strong data-testid="draft-changes">{changes > 0 && t('dashboard.edit.changes', { count: changes })}</strong>
        <button type="button" className="db-tool" disabled={history.past.length === 0} aria-label={t('dashboard.edit.undo')} title={t('dashboard.edit.undo')} onClick={() => setHistory(undo)}>
          <Undo2 className="db-icon" aria-hidden="true" />
        </button>
        <button type="button" className="db-tool" disabled={history.future.length === 0} aria-label={t('dashboard.edit.redo')} title={t('dashboard.edit.redo')} onClick={() => setHistory(redo)}>
          <Redo2 className="db-icon" aria-hidden="true" />
        </button>
        <button type="button" className="db-tool" onClick={() => setMore(true)}>
          {t('dashboard.edit.more')}
        </button>
        <button type="button" className="db-tool" onClick={onClose} data-testid="draft-close">
          {t('dashboard.edit.stop')}
        </button>
        {changes > 0 && (
          <button type="button" className="db-tool" onClick={() => (discard.asked ? leave() : discard.ask(true))} data-testid="draft-discard">
            {discard.asked ? t('dashboard.edit.discardSure') : t('dashboard.edit.discard')}
          </button>
        )}
        <button type="button" className="db-tool db-primary" disabled={changes === 0 || publishing || !online} onClick={() => (conflict ? setAsking(true) : void publish(base))} data-testid="draft-publish">
          {t('dashboard.edit.publish')}
        </button>
        {!online && <p role="status">{t('dashboard.edit.offline')}</p>}
        {conflict && (
          <p role="status" data-testid="draft-conflict">
            {t('dashboard.edit.conflict')}
          </p>
        )}
        {error && <p role="alert">{t(`dashboard.edit.errors.${error}`)}</p>}
      </div>
      <p className="sr-only" aria-live="assertive" data-testid="draft-said">
        {said}
      </p>
      <NameField className="db-title" value={draft.name} label={t('dashboard.edit.name')} placeholder={t('dashboard.title')} onChange={(name) => change((d) => rename(d, name))} />

      <div className="db-sections">
        {draft.sections.map((section, index) => (
          <SectionEditor
            key={section.id}
            section={section}
            first={index === 0}
            last={index === draft.sections.length - 1}
            drag={drag}
            onChange={change}
            onAdd={() => setPicker({ sectionId: section.id })}
            onMoved={(selectors) => (focusNext.current = selectors)}
          >
            {section.tiles.map((tile) => {
              const point = tile.custom ? undefined : pointOf(tile.point);
              const name = nameOf(tile);
              const common = {
                tile,
                now,
                online,
                drag: { dragged: drag.tileId === tile.id, drop: drag.target?.over === tile.id ? drag.target.edge : undefined },
                tools: (
                    <TileTools
                      tile={tile}
                      name={name}
                      point={point}
                      onWrite={() => setWriting({ sectionId: section.id, tile })}
                      drag={drag}
                      onStep={(by) => place(tile, stepTile(draft, tile.id, by))}
                      onPatch={(patch) => change((d) => patchTile(d, tile.id, patch))}
                      onRemove={() => {
                        focusNext.current = [`[data-add="${section.id}"]`];
                        change((d) => removeTile(d, tile.id));
                        setSaid(t('dashboard.edit.removed', { name }));
                      }}
                    />
                ),
              };
              return point ? <Tile key={tile.id} point={point} {...common} /> : <CustomTile key={tile.id} points={points} {...common} />;
            })}
          </SectionEditor>
        ))}
      </div>
      <div className="db-row">
        {draft.sections.length === 0 && (
          <button type="button" className="db-add" onClick={() => setPicker({ sectionId: null })} data-testid="tile-add">
            <Plus className="db-icon" aria-hidden="true" /> {t('dashboard.edit.addTile')}
          </button>
        )}
        <button type="button" className="db-add" onClick={() => change((d) => addSection(d))} data-testid="section-add">
          <Plus className="db-icon" aria-hidden="true" /> {t('dashboard.edit.addSection')}
        </button>
      </div>

      {drag.tileId && (
        <div ref={drag.ghost} className="db-ghost" aria-hidden="true">
          {draft.sections.flatMap((s) => s.tiles.filter((tile) => tile.id === drag.tileId).map(nameOf))}
        </div>
      )}
      {picker && (
        <PointPicker
          points={allPoints}
          shown={shownPoints}
          onPick={(point) => change((d) => addTile(d, picker.sectionId, point))}
          onWrite={() => {
            setWriting({ sectionId: picker.sectionId });
            setPicker(null);
          }}
          onClose={() => setPicker(null)}
        />
      )}
      {writing && (
        <CustomDialog
          custom={writing.tile?.custom ?? null}
          points={allPoints ?? []}
          onSave={(custom) => change((d) => (writing.tile ? patchTile(d, writing.tile.id, { custom }) : addCustom(d, writing.sectionId, custom)))}
          onClose={() => setWriting(null)}
        />
      )}
      {more && <MoreDialog id={id} name={published.name || t('dashboard.title')} changed={changes > 0} onDeleted={() => storeDraft(id, null)} onClose={() => setMore(false)} />}
      {asking && (
        <Dialog title={t('dashboard.edit.conflictTitle')} onClose={() => setAsking(false)} testId="draft-conflict-dialog">
          <div className="db-row">
            <button type="button" className="db-button" onClick={() => void publish(published.revision)}>
              {t('dashboard.edit.publishMine')}
            </button>
            <button type="button" className="db-button" onClick={leave}>
              {t('dashboard.edit.takeTheirs')}
            </button>
          </div>
        </Dialog>
      )}
    </div>
  );
}

interface SectionEditorProps {
  section: DashboardSection;
  first: boolean;
  last: boolean;
  drag: Drag;
  onChange: (next: (draft: Draft) => Draft) => void;
  onAdd: () => void;
  /** Where the focus belongs after the next change. */
  onMoved: (selectors: string[]) => void;
  children: React.ReactNode;
}

function SectionEditor({ section, first, last, drag, onChange, onAdd, onMoved, children }: SectionEditorProps) {
  const { t } = useTranslation();
  const name = section.name || t('dashboard.edit.unnamed');
  const move = (by: -1 | 1, key: string) => {
    // At the end of the page its button is disabled, the other one is not.
    onMoved([key, key === 'up' ? 'down' : 'up'].map((move) => `[data-section="${section.id}"] [data-move="${move}"]:enabled`));
    onChange((d) => moveSection(d, section.id, by));
  };
  return (
    <section data-section={section.id} data-testid="section" aria-label={name} data-drop={(drag.target?.sectionId === section.id && !drag.target.over) || undefined}>
      <div className="db-section-tools">
        <NameField value={section.name} label={t('dashboard.edit.sectionName')} placeholder={t('dashboard.edit.unnamed')} onChange={(text) => onChange((d) => renameSection(d, section.id, text))} />
        <button type="button" className="db-tool" data-move="up" disabled={first} aria-label={t('dashboard.edit.sectionUp', { name })} onClick={() => move(-1, 'up')}>
          <ArrowUp className="db-icon" aria-hidden="true" />
        </button>
        <button type="button" className="db-tool" data-move="down" disabled={last} aria-label={t('dashboard.edit.sectionDown', { name })} onClick={() => move(1, 'down')}>
          <ArrowDown className="db-icon" aria-hidden="true" />
        </button>
        <button type="button" className="db-tool" aria-label={t('dashboard.edit.sectionRemove', { name })} onClick={() => onChange((d) => removeSection(d, section.id))}>
          <Trash2 className="db-icon" aria-hidden="true" />
        </button>
      </div>
      {section.tiles.length > 0 && <div className="db-sheet">{children}</div>}
      <button type="button" className="db-add" data-add={section.id} onClick={onAdd} data-testid="tile-add">
        <Plus className="db-icon" aria-hidden="true" /> {t('dashboard.edit.addTile')}
      </button>
    </section>
  );
}

interface TileToolsProps {
  tile: DashboardTile;
  name: string;
  /** None for a custom tile. */
  point?: PointState;
  onWrite: () => void;
  drag: Drag;
  onStep: (by: -1 | 1) => void;
  onPatch: (patch: Partial<Pick<DashboardTile, 'size' | 'view' | 'first'>>) => void;
  onRemove: () => void;
}

const STEPS: Record<string, -1 | 1> = { ArrowLeft: -1, ArrowUp: -1, ArrowRight: 1, ArrowDown: 1 };

function TileTools({ tile, name, point, onWrite, drag, onStep, onPatch, onRemove }: TileToolsProps) {
  const { t } = useTranslation();
  const views = point ? viewsFor(point) : [];
  const viewName = (view: TileView) => t(`dashboard.edit.views.${view || (point?.definition.control ? 'control' : 'value')}`);
  return (
    <div className="db-tools">
      <button
        type="button"
        className="db-tool db-handle"
        data-handle={tile.id}
        aria-label={t('dashboard.edit.move', { name })}
        title={t('dashboard.edit.moveHint')}
        onPointerDown={(event) => drag.start(tile.id, event)}
        onKeyDown={(event) => {
          const by = STEPS[event.key];
          if (!by || drag.tileId) return;
          event.preventDefault();
          onStep(by);
        }}
      >
        <GripVertical className="db-icon" aria-hidden="true" />
      </button>
      <select className="db-tool" aria-label={t('dashboard.edit.size', { name })} value={tile.size} onChange={(event) => onPatch({ size: event.target.value as TileSize })}>
        {SIZES.map((size) => (
          <option key={size} value={size}>
            {t(`dashboard.edit.sizes.${size}`)}
          </option>
        ))}
      </select>
      {!point && (
        <button type="button" className="db-tool" aria-label={t('dashboard.edit.custom.edit', { name })} title={t('dashboard.edit.custom.edit', { name })} onClick={onWrite}>
          <Pencil className="db-icon" aria-hidden="true" />
        </button>
      )}
      {point && views.length > 1 && (
        <select className="db-tool" aria-label={t('dashboard.edit.view', { name })} value={viewOf(tile, point)} onChange={(event) => onPatch({ view: event.target.value as TileView })}>
          {views.map((view) => (
            <option key={view} value={view}>
              {viewName(view)}
            </option>
          ))}
        </select>
      )}
      <button type="button" className="db-tool db-end" aria-pressed={!!tile.first} aria-label={t('dashboard.edit.firstOn', { name })} title={t('dashboard.edit.firstHint')} onClick={() => onPatch({ first: !tile.first })}>
        <Smartphone className="db-icon" aria-hidden="true" /> {t('dashboard.first')}
      </button>
      <button type="button" className="db-tool" aria-label={t('dashboard.edit.removeTile', { name })} onClick={onRemove}>
        <X className="db-icon" aria-hidden="true" />
      </button>
    </div>
  );
}
