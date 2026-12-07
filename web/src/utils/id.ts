/**
 * A fresh random id (RFC 4122 version 4 UUID) for nodes and connections.
 *
 * `crypto.randomUUID` only exists in secure contexts (https or localhost);
 * the editor is often opened over plain http on a LAN address, so the same
 * UUID is built from `crypto.getRandomValues` there.
 */
export function generateId(): string {
  const c = globalThis.crypto;
  if (typeof c.randomUUID === 'function') return c.randomUUID();
  const bytes = c.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
