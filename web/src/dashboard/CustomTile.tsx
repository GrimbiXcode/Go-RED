import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { unitOf } from '../lib/points';
import type { DashboardTile, PointState } from '../types/generated';
import { conditionOf } from './condition';
import { SANDBOX_COLORS, sandboxDocument, type SandboxMessage, type SandboxPoint } from './sandbox';
import { usePointTexts } from './texts';
import { tileElementId, type TileProps } from './Tile';

const MIN_HEIGHT = 40;
const MAX_HEIGHT = 1200;

const colors = () => {
  const style = getComputedStyle(document.documentElement);
  return Object.fromEntries(SANDBOX_COLORS.map((name) => [name, style.getPropertyValue(name).trim()]));
};

/** Runs the HTML of a tile where it can do nothing but show its points. */
function Frame({ name, html, message }: { name: string; html: string; message: string }) {
  const frame = useRef<HTMLIFrameElement>(null);
  const [height, setHeight] = useState(90);
  const content = useMemo(() => sandboxDocument(html), [html]);
  const latest = useRef(message);
  latest.current = message;
  // Its origin is opaque, so there is none to name as the receiver.
  const post = useCallback(() => frame.current?.contentWindow?.postMessage(JSON.parse(latest.current), '*'), []);
  useEffect(post, [message, post]);
  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (!frame.current || event.source !== frame.current.contentWindow) return;
      const wanted: unknown = (event.data as { height?: unknown } | null)?.height;
      if (typeof wanted === 'number' && Number.isFinite(wanted)) setHeight(Math.min(MAX_HEIGHT, Math.max(MIN_HEIGHT, Math.ceil(wanted))));
    };
    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, []);
  return <iframe ref={frame} className="db-frame" title={name} sandbox="allow-scripts" referrerPolicy="no-referrer" srcDoc={content} style={{ height }} onLoad={post} data-testid="tile-frame" />;
}

/** A tile with content of its own. */
export function CustomTile({ tile, points, now, online, tools, drag }: Pick<TileProps, 'now' | 'online' | 'tools' | 'drag'> & { tile: DashboardTile; points: Record<string, PointState> }) {
  const { t } = useTranslation();
  const { full } = usePointTexts();
  const custom = tile.custom!;
  const known = custom.points.map((path) => points[path]).filter(Boolean);
  const message: SandboxMessage = {
    colors: colors(),
    points: Object.fromEntries(
      known.map((point): [string, SandboxPoint] => [
        point.path,
        { path: point.path, name: point.name, value: point.value, text: full(point) || t('dashboard.noValue'), unit: unitOf(point), level: point.level, condition: online ? conditionOf(point, now) : 'offline', updatedAt: point.updatedAt ?? null },
      ])
    ),
  };
  return (
    <div className="db-tile" data-size={tile.size} data-tone={online ? 'normal' : 'offline'} data-testid="tile" id={tileElementId(tile.id)} data-tile={tile.id} data-dragged={drag?.dragged || undefined} data-drop={drag?.drop}>
      {tools}
      <div className="db-tile-in" {...(tools ? { inert: '' } : {})}>
        {/* Reached from the headline like the name of any other tile. */}
        {custom.name && (
          <h3 className="db-name db-plain" tabIndex={-1}>
            {custom.name}
          </h3>
        )}
        <Frame name={custom.name || t('dashboard.customTile')} html={custom.html} message={JSON.stringify(message)} />
      </div>
    </div>
  );
}
