import { ApiError } from './client'

const DEFINITIVE_STATUS = new Set([400, 403, 404, 409, 422])

/** 400/403/404/409/422 are definitive; 408, 429, 5xx and network failures may have committed, so they keep the key. */
export async function reconcileDefinitiveFailure(
  error: unknown,
  resetKey: () => void,
  refresh: () => Promise<unknown>,
): Promise<boolean> {
  if (!(error instanceof ApiError) || !DEFINITIVE_STATUS.has(error.status)) return false
  resetKey()
  await refresh()
  return true
}
