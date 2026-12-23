import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { SavingsBox } from '@bank/core'
import { ApiError } from '../lib/api'
import { SchedulePanel } from './Savings'

const mockApi = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return { ...actual, api: (...args: unknown[]) => mockApi(...args) }
})

const box = { id: 'box-1', name: 'Viagem', schedule: null } as unknown as SavingsBox

function renderPanel(onChange = vi.fn()) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <SchedulePanel base="/v1/accounts/a/savings" box={box} onChange={onChange} />
    </QueryClientProvider>,
  )
  return onChange
}

const flush = () => act(async () => { await vi.advanceTimersByTimeAsync(0) })
const keyOf = (call: number) => mockApi.mock.calls[call][2].idempotent as string

async function openConfirm(amount = '50') {
  fireEvent.click(screen.getByRole('button', { name: /Programar depósito mensal/ }))
  fireEvent.change(screen.getByLabelText(/Quanto por mês/i), { target: { value: amount } })
  fireEvent.click(screen.getByRole('button', { name: 'Programar' }))
  await flush()
}
const confirm = async () => {
  fireEvent.click(screen.getByRole('button', { name: /^(Programar depósito|Tentar de novo)$/ }))
  await flush()
}

describe('SchedulePanel idempotency and feedback', () => {
  beforeEach(() => { vi.useFakeTimers(); mockApi.mockReset() })
  afterEach(() => { cleanup(); vi.useRealTimers() })

  it('sends a key, keeps the dialog pending for 1.5 to 2.5 s, then closes and refreshes', async () => {
    mockApi.mockResolvedValue(box)
    const onChange = renderPanel()
    await openConfirm()
    await confirm()
    expect(mockApi).toHaveBeenCalledTimes(1)
    expect(typeof keyOf(0)).toBe('string')
    expect(keyOf(0).length).toBeGreaterThan(8)
    await act(async () => { await vi.advanceTimersByTimeAsync(1400) })
    expect(onChange).not.toHaveBeenCalled()
    await act(async () => { await vi.advanceTimersByTimeAsync(1100) })
    expect(onChange).toHaveBeenCalledTimes(1)
  })

  it('resends the same key after an uncertain failure, and changes it after a definitive one', async () => {
    mockApi.mockRejectedValueOnce(new ApiError(503, 'UNAVAILABLE', 'fora'))
    mockApi.mockRejectedValueOnce(new ApiError(429, 'RATE', 'devagar'))
    mockApi.mockRejectedValueOnce(new ApiError(409, 'IDEMPOTENCY_CONFLICT', 'outros dados'))
    mockApi.mockResolvedValue(box)
    renderPanel()
    await openConfirm()
    await confirm()
    await act(async () => { await vi.advanceTimersByTimeAsync(2600) })
    await confirm()
    await act(async () => { await vi.advanceTimersByTimeAsync(2600) })
    await confirm()
    await act(async () => { await vi.advanceTimersByTimeAsync(2600) })
    expect(mockApi).toHaveBeenCalledTimes(3)
    expect(keyOf(1)).toBe(keyOf(0))
    expect(keyOf(2)).toBe(keyOf(0))
    await confirm()
    await act(async () => { await vi.advanceTimersByTimeAsync(2600) })
    expect(mockApi).toHaveBeenCalledTimes(4)
    expect(keyOf(3)).not.toBe(keyOf(0))
  })

  it('uses another key when the amount changes', async () => {
    mockApi.mockRejectedValueOnce(new TypeError('network'))
    mockApi.mockResolvedValue(box)
    renderPanel()
    await openConfirm('50')
    await confirm()
    await act(async () => { await vi.advanceTimersByTimeAsync(2600) })
    // The dialog stays open on error: cancel it, then edit the amount.
    fireEvent.click(screen.getAllByRole('button', { name: /^Cancelar/ })[1])
    fireEvent.change(screen.getByLabelText(/Quanto por mês/i), { target: { value: '80' } })
    fireEvent.click(screen.getByRole('button', { name: 'Programar' }))
    await flush()
    await confirm()
    await act(async () => { await vi.advanceTimersByTimeAsync(2600) })
    expect(keyOf(1)).not.toBe(keyOf(0))
  })
})
