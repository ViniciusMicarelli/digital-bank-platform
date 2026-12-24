import { describe, expect, it, vi } from 'vitest'
import { ApiError } from './client'
import { reconcileDefinitiveFailure } from './recovery'

describe('definitive request recovery', () => {
  it('refreshes state and clears the key after a 422', async () => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)

    await expect(reconcileDefinitiveFailure(new ApiError(422, 'INSUFFICIENT_FUNDS', 'no'), resetKey, refresh)).resolves.toBe(true)
    expect(resetKey).toHaveBeenCalledOnce()
    expect(refresh).toHaveBeenCalledOnce()
  })

  it('keeps the key after a network failure', async () => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)

    await expect(reconcileDefinitiveFailure(new TypeError('network error'), resetKey, refresh)).resolves.toBe(false)
    expect(resetKey).not.toHaveBeenCalled()
    expect(refresh).not.toHaveBeenCalled()
  })

  it('keeps the key after a 5xx failure', async () => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)

    await expect(reconcileDefinitiveFailure(new ApiError(503, 'UNAVAILABLE', 'try again'), resetKey, refresh)).resolves.toBe(false)
    expect(resetKey).not.toHaveBeenCalled()
    expect(refresh).not.toHaveBeenCalled()
  })

  it.each([400, 403, 404, 409, 422])('clears the key and refreshes after a definitive %i', async (status) => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)
    await expect(reconcileDefinitiveFailure(new ApiError(status, 'X', 'no'), resetKey, refresh)).resolves.toBe(true)
    expect(resetKey).toHaveBeenCalledOnce()
    expect(refresh).toHaveBeenCalledOnce()
  })

  it.each([408, 429])('keeps the same key after an uncertain %i', async (status) => {
    const resetKey = vi.fn()
    const refresh = vi.fn().mockResolvedValue(undefined)
    await expect(reconcileDefinitiveFailure(new ApiError(status, 'X', 'try later'), resetKey, refresh)).resolves.toBe(false)
    expect(resetKey).not.toHaveBeenCalled()
    expect(refresh).not.toHaveBeenCalled()
  })
})
