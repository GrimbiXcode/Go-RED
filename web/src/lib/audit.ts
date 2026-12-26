import type { AuditEntry } from '../types/generated';

/** Entries shown as one row: the saves of one person working on one flow. */
export interface AuditRow {
  /** The newest entry; its details cover all of them. */
  entry: AuditEntry;
  count: number;
  /** When the first of them was. */
  since: string;
}

/** Longer pauses begin a new row. */
const PAUSE_MS = 10 * 60 * 1000;

type NodeRef = { id: string; type: string; name?: string; fields?: string[] };

const together = (newer: AuditEntry, since: string, older: AuditEntry) =>
  newer.action.endsWith('.change') &&
  newer.action === older.action &&
  newer.result === 'ok' &&
  older.result === 'ok' &&
  newer.user === older.user &&
  newer.via === older.via &&
  newer.address === older.address &&
  newer.target === older.target &&
  Date.parse(since) - Date.parse(older.time) <= PAUSE_MS;

const list = (value: unknown): any[] => (Array.isArray(value) ? value : []);

/** The details of two saves, the older one first. */
function merge(older: Record<string, any> = {}, newer: Record<string, any> = {}): Record<string, any> {
  const out: Record<string, any> = { ...older, ...newer };
  for (const key of ['added', 'removed', 'changed']) {
    const byId = new Map<string, NodeRef>();
    for (const node of [...list(older[key]), ...list(newer[key])] as NodeRef[]) {
      const fields = [...new Set([...(byId.get(node.id)?.fields ?? []), ...(node.fields ?? [])])];
      byId.set(node.id, fields.length > 0 ? { ...node, fields } : node);
    }
    if (byId.size > 0) out[key] = [...byId.values()];
  }
  const settings = [...new Set([...list(older.settings), ...list(newer.settings)])];
  if (settings.length > 0) out.settings = settings;
  for (const key of ['moved', 'wires', 'groups', 'more']) {
    if (older[key] || newer[key]) out[key] = Math.max(older[key] ?? 0, newer[key] ?? 0);
  }
  return out;
}

/** Puts the saves of one sitting together; entries come newest first. */
export function groupAudit(entries: AuditEntry[]): AuditRow[] {
  const rows: AuditRow[] = [];
  for (const entry of entries) {
    const last = rows[rows.length - 1];
    if (last && together(last.entry, last.since, entry)) {
      last.entry = { ...last.entry, details: merge(entry.details, last.entry.details) };
      last.count++;
      last.since = entry.time;
    } else {
      rows.push({ entry, count: 1, since: entry.time });
    }
  }
  return rows;
}

const SHOWN = 6;

/** The details of an entry as short lines. */
export function auditDetails(entry: AuditEntry, t: (key: string, values?: Record<string, unknown>) => string): string[] {
  const details = entry.details ?? {};
  const lines: string[] = [];
  const rest: Record<string, unknown> = { ...details };
  for (const key of ['added', 'removed', 'changed']) {
    const nodes = list(details[key]) as NodeRef[];
    delete rest[key];
    if (nodes.length === 0) continue;
    const names = nodes.slice(0, SHOWN).map((n) => `${n.name || n.type}${n.fields?.length ? ` (${n.fields.map((f) => f.replace(/^config\./, '')).join(', ')})` : ''}`);
    const text = names.join(', ');
    lines.push(t(`audit.change.${key}`, { list: nodes.length > SHOWN ? t('audit.change.others', { list: text, count: nodes.length - SHOWN }) : text }));
  }
  for (const key of ['wires', 'moved', 'groups']) {
    if (details[key]) lines.push(t(`audit.change.${key}`, { count: details[key] }));
    delete rest[key];
  }
  if (list(details.settings).length > 0) lines.push(t('audit.change.settings', { list: list(details.settings).join(', ') }));
  delete rest.settings;
  delete rest.more;
  if (details.node) lines.push(t('audit.change.node', { name: details.nodeName || details.node }));
  delete rest.node;
  delete rest.nodeName;
  if (typeof details.error === 'string') {
    lines.push(details.error);
    delete rest.error;
    delete rest.status;
  }
  for (const [key, value] of Object.entries(rest)) {
    if (value !== undefined && value !== '') lines.push(`${key}: ${typeof value === 'string' ? value : JSON.stringify(value)}`);
  }
  return lines;
}
