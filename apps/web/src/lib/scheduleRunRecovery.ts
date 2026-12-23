import { ApiError } from './api'

const DEFINITIVE_STATUS = new Set([400, 403, 404, 409, 422])

/** 400/403/404/409/422 are definitive schedule-run results; 408, 429, 5xx and network failures are uncertain and keep the key. */
export async function reconcileScheduleRunFailure(
  error: unknown,
  resetKey: () => void,
  refresh: () => Promise<unknown>,
): Promise<boolean> {
  if (!(error instanceof ApiError) || !DEFINITIVE_STATUS.has(error.status)) return false
  resetKey()
  await refresh()
  return true
}
