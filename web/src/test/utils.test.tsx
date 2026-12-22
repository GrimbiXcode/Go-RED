import { describe, it, expect, vi, afterEach } from 'vitest';
import { fetchFlows, getWebSocketUrl } from '../utils/api';
import { errorMessage } from '../utils/errors';
import { generateId } from '../utils/id';

const UUID_V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe('generateId', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('returns distinct version 4 UUIDs', () => {
    const ids = new Set(Array.from({ length: 50 }, () => generateId()));
    expect(ids.size).toBe(50);
    for (const id of ids) expect(id).toMatch(UUID_V4);
  });

  it('builds a UUID from getRandomValues where randomUUID is missing (plain http)', () => {
    const real = globalThis.crypto;
    vi.stubGlobal('crypto', { getRandomValues: (array: Uint8Array) => real.getRandomValues(array) });
    expect(generateId()).toMatch(UUID_V4);
    expect(generateId()).not.toBe(generateId());
  });
});

describe('errorMessage', () => {
  it('uses the message of an Error and stringifies anything else', () => {
    expect(errorMessage(new Error('boom'))).toBe('boom');
    expect(errorMessage('plain')).toBe('plain');
    expect(errorMessage(42)).toBe('42');
  });

  it('says that the server cannot be reached, whatever the browser calls it', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
    const error = await fetchFlows().catch((reason) => reason);
    vi.unstubAllGlobals();
    expect(errorMessage(error)).toBe('The server cannot be reached');
  });
});

describe('getWebSocketUrl', () => {
  it('should return wss URL for https', () => {
    Object.defineProperty(globalThis, 'window', {
      value: { location: { protocol: 'https:', host: 'example.com' } },
      writable: true,
    });
    const url = getWebSocketUrl();
    expect(url).toBe('wss://example.com/ws');
  });

  it('should return ws URL for http', () => {
    Object.defineProperty(globalThis, 'window', {
      value: { location: { protocol: 'http:', host: 'localhost:3000' } },
      writable: true,
    });
    const url = getWebSocketUrl();
    expect(url).toBe('ws://localhost:3000/ws');
  });
});
