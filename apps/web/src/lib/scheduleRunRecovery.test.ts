import { describe, expect, it, vi } from 'vitest'
import { ApiError } from './api'
import { reconcileScheduleRunFailure } from './scheduleRunRecovery'

describe('schedule-run failure recovery', () => {
  it('clears the key and refreshes after a definitive 422', async () => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)

    await expect(reconcileScheduleRunFailure(new ApiError(422, 'INSUFFICIENT_FUNDS', 'no'), resetKey, refresh)).resolves.toBe(true)
    expect(resetKey).toHaveBeenCalledOnce()
    expect(refresh).toHaveBeenCalledOnce()
  })

  it('keeps the key and does not refresh after an ambiguous network failure', async () => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)

    await expect(reconcileScheduleRunFailure(new TypeError('network error'), resetKey, refresh)).resolves.toBe(false)
    expect(resetKey).not.toHaveBeenCalled()
    expect(refresh).not.toHaveBeenCalled()
  })

  it('keeps the key and does not refresh after a server failure', async () => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)

    await expect(reconcileScheduleRunFailure(new ApiError(503, 'UNAVAILABLE', 'try again'), resetKey, refresh)).resolves.toBe(false)
    expect(resetKey).not.toHaveBeenCalled()
    expect(refresh).not.toHaveBeenCalled()
  })

  it.each([400, 403, 404, 409, 422])('clears the key and refreshes after a definitive %i', async (status) => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)
    await expect(reconcileScheduleRunFailure(new ApiError(status, 'X', 'no'), resetKey, refresh)).resolves.toBe(true)
    expect(resetKey).toHaveBeenCalledOnce()
    expect(refresh).toHaveBeenCalledOnce()
  })

  it.each([408, 429])('keeps the same key after an uncertain %i', async (status) => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)
    await expect(reconcileScheduleRunFailure(new ApiError(status, 'X', 'try later'), resetKey, refresh)).resolves.toBe(false)
    expect(resetKey).not.toHaveBeenCalled()
    expect(refresh).not.toHaveBeenCalled()
  })
})
