/** The message of an error of any shape, for toasts and store error fields. */
export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
