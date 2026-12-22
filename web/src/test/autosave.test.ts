import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { AUTOSAVE_DELAY_MS, createAutosave } from '../store/autosave';

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('autosave', () => {
  it('fires once after the last of a burst of schedules', () => {
    const onFire = vi.fn();
    const autosave = createAutosave(onFire);
    autosave.schedule();
    vi.advanceTimersByTime(AUTOSAVE_DELAY_MS - 1);
    autosave.schedule();
    expect(autosave.isScheduled()).toBe(true);
    vi.advanceTimersByTime(AUTOSAVE_DELAY_MS - 1);
    expect(onFire).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onFire).toHaveBeenCalledTimes(1);
    expect(autosave.isScheduled()).toBe(false);
  });

  it('cancel and reset drop a scheduled save', () => {
    const onFire = vi.fn();
    const autosave = createAutosave(onFire, 10);
    autosave.schedule();
    autosave.cancel();
    autosave.schedule();
    autosave.reset();
    vi.advanceTimersByTime(100);
    expect(onFire).not.toHaveBeenCalled();
  });

  it('idle waits for the save in flight, whether it succeeds or fails', async () => {
    const autosave = createAutosave(() => undefined);
    let finish!: (value: string) => void;
    const result = autosave.run(() => new Promise<string>((resolve) => (finish = resolve)));
    let idle = false;
    const waiting = autosave.idle().then(() => (idle = true));
    await Promise.resolve();
    expect(idle).toBe(false);
    finish('saved');
    await expect(result).resolves.toBe('saved');
    await waiting;
    expect(idle).toBe(true);

    const failing = expect(autosave.run(() => Promise.reject(new Error('boom')))).rejects.toThrow('boom');
    await expect(autosave.idle()).resolves.toBeUndefined();
    await failing;
    await expect(autosave.idle()).resolves.toBeUndefined();
  });
});
