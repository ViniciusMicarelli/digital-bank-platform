import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@bank/core'
import { StatementPage } from './Home'

const mockApi = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return {
    ...actual,
    api: (...args: unknown[]) => mockApi(...args),
    apiText: vi.fn().mockResolvedValue(''),
  }
})

vi.mock('../app/queries', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../app/queries')>()
  return {
    ...actual,
    useAccount: () => ({ id: 'acc-1', status: 'ACTIVE', number: '0001-9' }),
  }
})

function renderStatement() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <StatementPage />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('StatementPage (Home) panelId', () => {
  beforeEach(() => {
    mockApi.mockResolvedValue({ items: [], next_cursor: '' })
  })

  afterEach(() => {
    cleanup()
    mockApi.mockReset()
  })

  it('wires statement tabs to statement-tabpanel and updates aria-labelledby on tab change', async () => {
    renderStatement()
    const tabs = screen.getAllByRole('tab')
    const panel = screen.getByRole('tabpanel')

    expect(panel.id).toBe('statement-tabpanel')
    expect(tabs.map((t) => t.id)).toEqual(['ALL', 'CREDIT', 'DEBIT'].map((id) => `statement-tabpanel-tab-${id}`))
    for (const tab of tabs) expect(tab).toHaveAttribute('aria-controls', 'statement-tabpanel')
    expect(panel).toHaveAttribute('aria-labelledby', 'statement-tabpanel-tab-ALL')
    expect(panel).toHaveAccessibleName('Tudo')

    fireEvent.click(screen.getByRole('tab', { name: 'Entradas' }))
    expect(panel).toHaveAttribute('aria-labelledby', 'statement-tabpanel-tab-CREDIT')
    expect(panel).toHaveAccessibleName('Entradas')
    for (const tab of screen.getAllByRole('tab')) expect(tab).toHaveAttribute('aria-controls', 'statement-tabpanel')

    fireEvent.click(screen.getByRole('tab', { name: 'Saídas' }))
    expect(panel).toHaveAttribute('aria-labelledby', 'statement-tabpanel-tab-DEBIT')
    expect(panel).toHaveAccessibleName('Saídas')
  })

  it('shows friendly empty state with "Limpar filtros" and restores items + focus when cleared', async () => {
    const sampleItem = {
      id: 'tx-1',
      type: 'PIX_IN',
      direction: 'CREDIT',
      amount: { amount: '150.00', currency: 'BRL' },
      counterparty_name: 'Maria Silva',
      description: 'Pix recebido',
      occurred_at: new Date().toISOString(),
    }
    mockApi.mockImplementation((_method: string, path: string) => {
      if (path.includes('direction=DEBIT') || path.includes('q=inexistente')) {
        return Promise.resolve({ items: [], next_cursor: '' })
      }
      return Promise.resolve({ items: [sampleItem], next_cursor: 'cursor-2' })
    })

    renderStatement()

    expect(await screen.findByText('Maria Silva')).toBeInTheDocument()
    expect(screen.getByRole('search', { name: 'Filtros do extrato' })).toBeInTheDocument()
    expect(screen.getByRole('tablist', { name: 'Filtrar movimentações por tipo' })).toBeInTheDocument()
    expect(screen.getByRole('navigation', { name: 'Paginação do extrato' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Carregar mais lançamentos' })).toBeInTheDocument()

    const searchInput = screen.getByRole('searchbox', { name: 'Buscar no extrato' })
    fireEvent.change(searchInput, { target: { value: 'inexistente' } })
    fireEvent.click(screen.getByRole('tab', { name: 'Saídas' }))

    expect(await screen.findByText('Nada encontrado com esses filtros.')).toBeInTheDocument()
    const clearBtn = screen.getByRole('button', { name: 'Limpar filtros' })
    fireEvent.click(clearBtn)

    await waitFor(() => {
      expect(searchInput).toHaveValue('')
      expect(searchInput).toHaveFocus()
    })
    expect(await screen.findByText('Maria Silva')).toBeInTheDocument()
  })

  it('shows error state and retries the query when "Tentar novamente" is clicked', async () => {
    const sampleItem = {
      id: 'tx-2',
      type: 'PIX_OUT',
      direction: 'DEBIT',
      amount: { amount: '42.00', currency: 'BRL' },
      counterparty_name: 'Padaria Central',
      description: 'Compra',
      occurred_at: new Date().toISOString(),
    }
    mockApi
      .mockRejectedValueOnce(new ApiError(503, 'UNAVAILABLE', 'Serviço indisponível'))
      .mockResolvedValueOnce({ items: [sampleItem], next_cursor: '' })

    renderStatement()

    expect(await screen.findByRole('alert')).toHaveTextContent(/indisponível|503|UNAVAILABLE/i)
    const retryBtn = screen.getByRole('button', { name: 'Tentar novamente' })
    fireEvent.click(retryBtn)

    expect(await screen.findByText('Padaria Central')).toBeInTheDocument()
  })
})
