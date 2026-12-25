import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import type { BufferView } from '../types/generated';

/** A buffer inside of a value, as the server sends it (dto.BufferView). */
export function isBufferView(value: unknown): value is BufferView {
  if (typeof value !== 'object' || value === null) return false;
  const view = value as Partial<BufferView>;
  return view.type === 'Buffer' && typeof view.length === 'number' && typeof view.base64 === 'string' && Object.keys(value).length === 3;
}

/** The bytes a view holds, which may be fewer than its length. */
export function bytesOf(view: BufferView): Uint8Array {
  try {
    return Uint8Array.from(atob(view.base64), (char) => char.charCodeAt(0));
  } catch {
    return new Uint8Array();
  }
}

/** Bytes from hexadecimal text, as Node-RED's context API writes them. */
export function bytesOfHex(hex: string): Uint8Array {
  return Uint8Array.from(hex.match(/[0-9a-f]{2}/gi) ?? [], (pair) => parseInt(pair, 16));
}

export function toHex(bytes: Uint8Array): string {
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join(' ');
}

const WIDTH = 8;

/** Rows of offset, hexadecimal and ASCII; other characters are dots. */
export function dumpRows(bytes: Uint8Array): { offset: string; hex: string; text: string }[] {
  const rows = [];
  for (let at = 0; at < bytes.length; at += WIDTH) {
    const part = bytes.subarray(at, at + WIDTH);
    rows.push({
      offset: at.toString(16).padStart(4, '0'),
      hex: toHex(part).padEnd(WIDTH * 3 - 1),
      text: Array.from(part, (byte) => (byte >= 0x20 && byte < 0x7f ? String.fromCharCode(byte) : '.')).join(''),
    });
  }
  return rows;
}

/** A buffer as a hex dump. length is its real size, if bytes is only the start. */
export function HexDump({ bytes, length = bytes.length }: { bytes: Uint8Array; length?: number }) {
  const { t } = useTranslation();
  const rows = useMemo(() => dumpRows(bytes), [bytes]);
  return (
    <div data-testid="hex-dump" className="font-mono text-2xs leading-4 max-h-48 overflow-auto">
      {rows.map((row) => (
        <div key={row.offset} className="whitespace-pre">
          <span className="text-faint select-none">{row.offset}</span> <span className="text-accent-text">{row.hex}</span> <span className="text-ok-text">{row.text}</span>
        </div>
      ))}
      {length > bytes.length && <div className="text-faint">{t('buffer.more', { count: length - bytes.length })}</div>}
    </div>
  );
}
