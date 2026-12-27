import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Dispute } from '@bank/core'
import { DisputeItem } from './Backoffice'

const mockApi = vi.fn()
let counter = 0

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return { ...actual, api: (...args: unknown[]) => mockApi(...args), newIdempotencyKey: () => `idem-key-${++counter}-padding` }
})

const base: Dispute = {
  id: 'd-1', authorization_id: 'a-1', card_id: 'c-1', account_id: 'acc-1', reason: 'NOT_RECEIVED',
  amount: { amount: '80.00', currency: 'BRL' }, description: '', status: 'WON', decided_by: 'ana', decision_reason: '',
  created_at: '2026-12-01T10:00:00Z', merchant_name: 'LOJA X', purchased_at: '2026-11-20T10:00:00Z', case_stage: 'CHARGEBACK_DECIDED',
}

function renderItem(item: Dispute) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(<QueryClientProvider client={client}><ul><DisputeItem item={item} onOpen={() => {}} /></ul></QueryClientProvider>)
}

describe('back office dispute steps', () => {
  beforeEach(() => { mockApi.mockReset().mockResolvedValue({}); counter = 0 })
  afterEach(cleanup)

  it('registers a representment with a reason and an Idempotency-Key', async () => {
    renderItem(base)
    expect(screen.getByRole('button', { name: 'Registrar reapresentação' })).toBeDisabled()
    fireEvent.change(screen.getByLabelText(/Motivo/), { target: { value: 'Entrega comprovada' } })
    fireEvent.click(screen.getByRole('button', { name: 'Registrar reapresentação' }))
    await waitFor(() => expect(mockApi).toHaveBeenCalledTimes(1))
    const [method, path, opts] = mockApi.mock.calls[0]
    expect(method).toBe('POST')
    expect(path).toBe('/v1/backoffice/disputes/d-1/representment')
    expect(opts.body).toEqual({ reason: 'Entrega comprovada' })
    expect(typeof opts.idempotent).toBe('string')
  })

  it('takes a case in arbitration to the final decision', async () => {
    renderItem({ ...base, case_stage: 'ARBITRATION' })
    expect(screen.queryByRole('button', { name: 'Registrar reapresentação' })).toBeNull()
    fireEvent.change(screen.getByLabelText(/Motivo/), { target: { value: 'A bandeira decidiu' } })
    fireEvent.click(screen.getByRole('button', { name: /Decidir contra/ }))
    await waitFor(() => expect(mockApi).toHaveBeenCalledTimes(1))
    expect(mockApi.mock.calls[0][1]).toBe('/v1/backoffice/disputes/d-1/arbitration/decide')
    expect(mockApi.mock.calls[0][2].body).toEqual({ reason: 'A bandeira decidiu', won: false })
  })

  it('a still-open dispute keeps the accept and reject buttons', () => {
    renderItem({ ...base, status: 'OPEN', case_stage: undefined })
    expect(screen.getByRole('button', { name: /Aceitar e estornar/ })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Levar à arbitragem' })).toBeNull()
  })

  it('a settled dispute offers neither accept/reject nor case steps', () => {
    renderItem({ ...base, status: 'LOST', case_stage: undefined })
    expect(screen.queryByRole('button', { name: /Aceitar e estornar/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Recusar' })).toBeNull()
    renderItem({ ...base, case_stage: 'FINAL', final_outcome: 'LOST' })
    expect(screen.queryByRole('button', { name: 'Levar à arbitragem' })).toBeNull()
  })
})
