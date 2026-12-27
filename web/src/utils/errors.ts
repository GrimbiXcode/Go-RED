import i18n from '../i18n';

/** A request that never reached the server. */
export class OfflineError extends Error {
  constructor() {
    super('server unreachable');
    this.name = 'OfflineError';
  }
}

/** The message of an error of any shape, for toasts and store error fields. */
export function errorMessage(error: unknown): string {
  if (error instanceof OfflineError) return i18n.t('toast.offline');
  if ((error as { status?: unknown } | null)?.status === 403) return i18n.t('access.denied'); // ApiError
  return error instanceof Error ? error.message : String(error);
}
