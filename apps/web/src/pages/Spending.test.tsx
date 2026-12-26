import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { SpendingPage } from './Spending'

const mockApi = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return { ...actual, api: (...args: unknown[]) => mockApi(...args) }
})

vi.mock('../app/queries', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../app/queries')>()
  return {
    ...actual,
    useAccount: () => ({ id: 'acc-1', status: 'ACTIVE', number: '0001-9' }),
  }
})

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <SpendingPage />
    </QueryClientProvider>,
  )
}

const brl = (amount: string) => ({ amount, currency: 'BRL' })

const sampleSummary = {
  month: '2026-12',
  total: brl('300.00'),
  previous_total: brl('200.00'),
  categories: [
    { category: 'FOOD', amount: brl('200.00'), count: 3 },
    { category: 'TRANSPORT', amount: brl('100.00'), count: 2 },
  ],
  merchants: [
    { name: 'Padaria Central', category: 'FOOD', amount: brl('120.00'), count: 2 },
  ],
}

const sampleBudgets = {
  budgets: [
    { category: 'FOOD', amount: brl('500.00'), spent: brl('200.00') },
  ],
}

const isSummary = (args: unknown[]) => String(args[1]).includes('/spending?')
const isBudgets = (args: unknown[]) => String(args[1]).includes('/budgets?')

beforeEach(() => mockApi.mockReset())
afterEach(cleanup)

describe('SpendingPage', () => {
  it('renders spending categories, comparison, top merchants, and budgets meter', async () => {
    mockApi.mockImplementation(async (...args: unknown[]) =>
      isSummary(args) ? sampleSummary : sampleBudgets)

    renderPage()

    expect(await screen.findByText('Padaria Central')).toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'Gastos por categoria' })).toBeInTheDocument()
    expect(screen.getByText(/50% a mais que no mês anterior/)).toBeInTheDocument()
    expect(screen.getByText('Alimentação · 2 compras')).toBeInTheDocument()

    const meter = await screen.findByRole('meter', { name: 'Alimentação' })
    expect(meter).toHaveAttribute('aria-valuenow', '40')
    expect(screen.getByRole('button', { name: 'Próximo mês' })).toBeDisabled()
  })

  it('shows an error alert and retries when the spending summary fails to load', async () => {
    let fail = true
    mockApi.mockImplementation(async (...args: unknown[]) => {
      if (isBudgets(args)) return sampleBudgets
      if (fail) throw new ApiError(503, 'UNAVAILABLE', 'serviço indisponível')
      return sampleSummary
    })

    renderPage()

    expect(await screen.findByRole('alert')).toHaveTextContent('Não foi possível concluir (UNAVAILABLE).')
    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))

    expect(await screen.findByText('Padaria Central')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
  })

  it('shows an error alert instead of empty state when budgets fail to load and retries', async () => {
    let fail = true
    mockApi.mockImplementation(async (...args: unknown[]) => {
      if (isSummary(args)) return sampleSummary
      if (fail) throw new ApiError(500, 'INTERNAL', 'erro ao carregar orçamentos')
      return sampleBudgets
    })

    renderPage()

    expect(await screen.findByRole('alert')).toHaveTextContent('Não foi possível concluir (INTERNAL).')
    expect(screen.queryByText(/Defina quanto quer gastar por mês/)).not.toBeInTheDocument()

    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))

    expect(await screen.findByRole('meter', { name: 'Alimentação' })).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
  })

  it('navigates to the previous month and enables next month button', async () => {
    mockApi.mockImplementation(async (...args: unknown[]) =>
      isSummary(args) ? sampleSummary : { budgets: [] })

    renderPage()
    await screen.findByText('Padaria Central')

    const next = screen.getByRole('button', { name: 'Próximo mês' })
    expect(next).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: 'Mês anterior' }))
    await waitFor(() => expect(next).toBeEnabled())
  })
})
