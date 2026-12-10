import { ApiError } from './client'

/** A client error is definitive; network and server errors may have committed. */
export async function reconcileDefinitiveFailure(
  error: unknown,
  resetKey: () => void,
  refresh: () => Promise<unknown>,
): Promise<boolean> {
  if (!(error instanceof ApiError) || error.status < 400 || error.status >= 500) return false
  resetKey()
  await refresh()
  return true
}
