import { afterEach, describe, expect, it, vi } from 'vitest'
import { withMinDuration } from './actionTiming'

describe('withMinDuration', () => {
  afterEach(() => vi.useRealTimers())

  it('waits a randomized minimum between 1.5 and 2.5 seconds', async () => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0.9999)
    const result = withMinDuration(Promise.resolve('sent'))
    let settled = false
    void result.then(() => { settled = true })

    await vi.advanceTimersByTimeAsync(2499)
    expect(settled).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    await expect(result).resolves.toBe('sent')
  })

  it('adds no time when the request is already slower than the floor', async () => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0)
    const result = withMinDuration(new Promise((resolve) => window.setTimeout(() => resolve('slow'), 3000)))

    await vi.advanceTimersByTimeAsync(2999)
    let settled = false
    void result.then(() => { settled = true })
    await vi.advanceTimersByTimeAsync(1)
    await expect(result).resolves.toBe('slow')
    expect(settled).toBe(true)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('preserves the original error after the minimum duration', async () => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0)
    const error = new Error('declined')
    const result = withMinDuration(Promise.reject(error))
    const assertion = expect(result).rejects.toBe(error)

    await vi.advanceTimersByTimeAsync(1499)
    await vi.advanceTimersByTimeAsync(1)
    await assertion
  })
})
