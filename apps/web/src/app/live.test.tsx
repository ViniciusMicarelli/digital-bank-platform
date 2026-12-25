import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as core from '@bank/core'
import { LiveNotifications } from './live'

describe('LiveNotifications', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('clears the 1.5s invalidation timers on unmount', () => {
    const qc = new QueryClient()
    const invalidateSpy = vi.spyOn(qc, 'invalidateQueries')
    const closeSpy = vi.fn()

    vi.spyOn(core, 'openStream').mockImplementation((opts) => {
      opts.onStatus?.(true)
      opts.onEvent?.({
        event: 'notification',
        data: JSON.stringify({
          id: 'n1',
          category: 'PIX',
          title: 'Pix recebido',
          body: 'R$ 10,00',
          read: false,
          created_at: '2026-01-01T00:00:00Z',
        }),
      })
      return closeSpy
    })

    const { unmount } = render(
      <QueryClientProvider client={qc}>
        <LiveNotifications>
          <div>child</div>
        </LiveNotifications>
      </QueryClientProvider>,
    )

    const callsBeforeUnmount = invalidateSpy.mock.calls.length
    expect(callsBeforeUnmount).toBeGreaterThan(0)

    unmount()
    expect(closeSpy).toHaveBeenCalledTimes(1)

    vi.advanceTimersByTime(10_000)
    expect(invalidateSpy).toHaveBeenCalledTimes(callsBeforeUnmount)
  })
})
