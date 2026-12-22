/**
 * Debounce timer and in-flight bookkeeping for the flow autosave.
 *
 * The flow store decides what a save is (`flushSave`: version counters,
 * `PUT /api/flows/{id}`, save state); this module only decides when it runs
 * and lets callers wait for the save already on the wire, so two saves of
 * the same flow never overlap.
 */

export const AUTOSAVE_DELAY_MS = 600;

export interface Autosave {
  /** (Re)starts the debounce timer; when it fires, `onFire` runs. */
  schedule(): void;
  /** Drops a scheduled save. */
  cancel(): void;
  /** True while a save is scheduled but not started. */
  isScheduled(): boolean;
  /** Runs `task` as the in-flight save and returns its result. */
  run<T>(task: () => Promise<T>): Promise<T>;
  /** Resolves once no save is in flight, whatever the outcome of the last one. */
  idle(): Promise<void>;
  /** True while a save is on the wire. */
  isSaving(): boolean;
  /** Cancels the timer and forgets the in-flight save (tests). */
  reset(): void;
}

export function createAutosave(onFire: () => void, delayMs: number = AUTOSAVE_DELAY_MS): Autosave {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let inFlight: Promise<void> | null = null;

  const cancel = () => {
    if (timer) {
      clearTimeout(timer);
      timer = null;
    }
  };

  return {
    schedule() {
      cancel();
      timer = setTimeout(() => {
        timer = null;
        onFire();
      }, delayMs);
    },
    cancel,
    isScheduled: () => timer !== null,
    async run(task) {
      const promise = task();
      const settled = promise.then(
        () => undefined,
        () => undefined
      );
      inFlight = settled;
      try {
        return await promise;
      } finally {
        if (inFlight === settled) inFlight = null;
      }
    },
    async idle() {
      while (inFlight) await inFlight;
    },
    isSaving: () => inFlight !== null,
    reset() {
      cancel();
      inFlight = null;
    },
  };
}
