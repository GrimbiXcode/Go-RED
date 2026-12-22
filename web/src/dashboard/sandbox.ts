import type { PointState } from '../types/generated';
import type { Condition } from './condition';

/**
 * The document of a custom tile (docs/PROTOCOL.md, "Custom tiles"). It runs
 * in an iframe with an origin of its own, so it reaches neither the session
 * nor the page. Its policy forbids the network; the page's own policy
 * (frame-src in spaHandler) keeps it from leaving for another address, where
 * the values would go along.
 */

/** What a custom tile gets to know about a point. */
export interface SandboxPoint {
  path: string;
  name: string;
  value: PointState['value'];
  /** The value as the dashboard writes it, with its unit. */
  text: string;
  unit: string;
  level: PointState['level'];
  condition: Condition | 'offline';
  updatedAt: string | null;
}

export interface SandboxMessage {
  points: Record<string, SandboxPoint>;
  colors: Record<string, string>;
}

/**
 * The design tokens a custom tile can use, under the same names. color-scheme
 * goes along because a browser paints an opaque ground below a frame whose
 * scheme differs from that of the page.
 */
export const SANDBOX_COLORS = ['color-scheme', '--bg-panel', '--bg-sunken', '--fg', '--fg-muted', '--line', '--accent-text', '--warn-text', '--alarm'];

const POLICY = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'";

// Runs in the frame before the content of the tile.
const PRELUDE = `(() => {
  const listeners = [];
  let ready = false;
  const gored = window.gored = {
    points: {},
    onChange(listener) {
      listeners.push(listener);
      if (ready) listener(gored.points);
    },
  };
  const fill = () => {
    for (const element of document.querySelectorAll('[data-point]')) {
      const point = gored.points[element.getAttribute('data-point')];
      element.textContent = point ? point.text : '';
    }
  };
  addEventListener('message', (event) => {
    if (event.source !== parent) return;
    for (const [name, value] of Object.entries(event.data.colors)) document.documentElement.style.setProperty(name, value);
    gored.points = event.data.points;
    ready = true;
    fill();
    for (const listener of listeners) {
      try { listener(gored.points); } catch (error) { console.error(error); }
    }
  });
  addEventListener('DOMContentLoaded', () => {
    fill();
    new ResizeObserver(() => parent.postMessage({ height: document.documentElement.getBoundingClientRect().height }, '*')).observe(document.documentElement);
  });
})();`;

const STYLE = 'html{color-scheme:light dark;color:var(--fg);background:transparent;font:16px/1.45 system-ui,sans-serif}body{margin:0;overflow-wrap:anywhere}';

export const sandboxDocument = (html: string): string =>
  `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${POLICY}"><style>${STYLE}</style><script>${PRELUDE}</script></head><body>${html}</body></html>`;
