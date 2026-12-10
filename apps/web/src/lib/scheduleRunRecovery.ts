import { ApiError } from './api'

/** A 4xx is a definitive schedule-run result; network/server failures are ambiguous. */
export async function reconcileScheduleRunFailure(
  error: unknown,
  resetKey: () => void,
  refresh: () => Promise<unknown>,
): Promise<boolean> {
  if (!(error instanceof ApiError) || error.status < 400 || error.status >= 500) return false
  resetKey()
  await refresh()
  return true
}
