import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Clock, OctagonAlert, TriangleAlert, Unplug } from 'lucide-react';
import type { DashboardTile, PointState } from '../types/generated';
import { conditionOf, triggers } from './condition';
import { Control, PendingBar, useOperation, useOperationNote } from './controls';
import { HistoryView, Spark } from './History';
import { hasHistory } from './historyData';
import { Content } from './rich';
import { usePointTexts, Value } from './texts';
import { scaleOf, viewOf } from './views';

export const tileElementId = (tileId: string) => `tile-${tileId}`;

export function StatusIcon({ point, now }: { point: PointState; now: number }) {
  const condition = conditionOf(point, now);
  const Icon = condition === 'stopped' || (condition === 'empty' && !point.active) ? Unplug : condition !== 'current' ? Clock : point.level === 'alarm' ? OctagonAlert : TriangleAlert;
  return <Icon className="db-icon" aria-hidden="true" />;
}

export const toneOf = (point: PointState, now: number) => (conditionOf(point, now) !== 'current' ? 'stale' : point.level);

/** A number on its scale, with marks at the limits. */
function Bar({ point }: { point: PointState }) {
  const { t } = useTranslation();
  const { full, limit } = usePointTexts();
  const { min, max } = scaleOf(point)!;
  const at = (value: number) => `${Math.min(100, Math.max(0, ((value - min) / (max - min)) * 100))}%`;
  const { value } = point;
  const known = typeof value === 'number';
  const marks = Object.values(point.definition.limits).filter((mark): mark is number => typeof mark === 'number' && mark >= min && mark <= max);
  const label = t('dashboard.scale', { min: limit(point, min), max: limit(point, max) });
  return (
    <>
      <Value point={point} />
      <span
        className="db-meter"
        role="meter"
        aria-label={`${point.name}, ${label}`}
        aria-valuemin={min}
        aria-valuemax={max}
        aria-valuenow={known ? Math.min(max, Math.max(min, value)) : min}
        aria-valuetext={known ? full(point) : t('dashboard.noValue')}
        title={label}
      >
        {known && <b style={{ width: at(value) }} />}
        {marks.map((mark, index) => (
          <i key={index} style={{ left: at(mark) }} />
        ))}
      </span>
    </>
  );
}

/** A value, with as much of its history as the tile has room for. */
function Reading({ tile, point, tone, any }: { tile: DashboardTile; point: PointState; tone: string; any: boolean }) {
  if (tile.size === 'small' || !hasHistory(point)) return <Content point={point} any={any} short={tile.size === 'small'} />;
  if (tile.size === 'large' || point.kind === 'boolean') {
    return (
      <>
        <Value point={point} />
        <HistoryView point={point} any={any} tone={tone} />
      </>
    );
  }
  return (
    <span className="db-with-spark">
      <Value point={point} />
      <Spark point={point} any={any} />
    </span>
  );
}

export interface TileProps {
  tile: DashboardTile;
  point: PointState;
  now: number;
  online: boolean;
  /** The login may only look at the dashboard. */
  locked?: boolean;
  onOpen?: () => void;
  /** While editing: the tools above the tile, whose content does nothing then. */
  tools?: ReactNode;
  /** While editing: how the tile takes part in dragging. */
  drag?: { dragged: boolean; drop?: string };
}

export function Tile({ tile, point, now, online, locked = false, onOpen, tools, drag }: TileProps) {
  const { status } = usePointTexts();
  const tone = online ? toneOf(point, now) : 'offline';
  const text = online ? status(point, now) : '';
  const operation = useOperation(point.path);
  const note = useOperationNote(point, operation, now, online, locked);
  const view = viewOf(tile, point);
  const { control } = point.definition;
  // Who may only look sees the value, not a control that does nothing. A
  // button or form has nothing else to show.
  const operable = !!control && view === '' && (!locked || triggers(control));
  return (
    <div className="db-tile" data-size={tile.size} data-tone={tone} data-testid="tile" id={tileElementId(tile.id)} data-tile={tile.id} data-dragged={drag?.dragged || undefined} data-drop={drag?.drop}>
      {tools}
      {/* React 18 does not know inert as a property. */}
      <div className="db-tile-in" {...(tools ? { inert: '' } : {})}>
        <button type="button" className="db-name" onClick={onOpen}>
          {point.name}
        </button>
        {operable ? <Control point={point} operation={operation} online={online} locked={locked} /> : view === 'bar' ? <Bar point={point} /> : <Reading tile={tile} point={point} tone={tone} any={!!tools} />}
        {text && (
          <span className="db-status" data-testid="tile-status">
            <StatusIcon point={point} now={now} /> {text}
          </span>
        )}
        {operable && (
          <span className="db-note" aria-live="polite" data-testid="tile-note">
            {note}
          </span>
        )}
      </div>
      {online && operable && point.command?.status === 'pending' && <PendingBar key={point.command.id} point={point} now={now} />}
    </div>
  );
}
