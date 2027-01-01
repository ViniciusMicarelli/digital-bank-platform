import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { TaxReportPage } from './TaxReport'

const mockApi = vi.fn()
const mockUseAccounts = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return { ...actual, api: (...args: unknown[]) => mockApi(...args) }
})

vi.mock('../app/queries', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../app/queries')>()
  return { ...actual, useAccounts: () => mockUseAccounts() }
})

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <TaxReportPage />
    </QueryClientProvider>,
  )
}

const activeAccount = { id: 'acc-1', branch: '0001', number: '12345-6', status: 'ACTIVE' }
const closedAccount = { id: 'acc-2', branch: '0001', number: '99999-0', status: 'CLOSED' }

const baseReport = {
  year: 2026,
  complete: true,
  generated_at: '2027-01-01T12:00:00Z',
  holder: { name: 'Ana Silva', document: '123.456.789-00' },
  account: { branch: '0001', number: '12345-6' },
  checking: {
    balance_start: { amount: '100.00', currency: 'BRL' },
    balance_end: { amount: '250.00', currency: 'BRL' },
  },
  savings: {
    boxes: [
      {
        name: 'Reserva',
        status: 'ACTIVE',
        balance_start: { amount: '500.00', currency: 'BRL' },
        balance_end: { amount: '800.00', currency: 'BRL' },
        yielded: { amount: '42.00', currency: 'BRL' },
      },
      {
        name: 'Viagem',
        status: 'CLOSED',
        balance_start: { amount: '100.00', currency: 'BRL' },
        balance_end: { amount: '0.00', currency: 'BRL' },
        yielded: { amount: '3.00', currency: 'BRL' },
      },
    ],
    balance_start: { amount: '600.00', currency: 'BRL' },
    balance_end: { amount: '800.00', currency: 'BRL' },
    yielded: { amount: '45.00', currency: 'BRL' },
  },
}

beforeEach(() => {
  mockApi.mockReset()
  mockUseAccounts.mockReset()
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('TaxReportPage', () => {
  it('shows empty state when the user has no accounts', async () => {
    mockUseAccounts.mockReturnValue({ data: [] })
    renderPage()
    expect(await screen.findByText('Você ainda não tem conta.')).toBeInTheDocument()
    expect(mockApi).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: /Imprimir/ })).not.toBeInTheDocument()
  })

  it('renders holder, balances, savings boxes, yields and triggers print', async () => {
    mockUseAccounts.mockReturnValue({ data: [activeAccount] })
    mockApi.mockResolvedValue(baseReport)
    const printSpy = vi.spyOn(window, 'print').mockImplementation(() => {})

    renderPage()

    expect(await screen.findByText(/Ana Silva · CPF 123\.456\.789-00/)).toBeInTheDocument()
    expect(screen.getByText(/Ag\. 0001 · Conta 12345-6/)).toBeInTheDocument()
    expect(screen.getByText('Conta corrente')).toBeInTheDocument()
    expect(screen.getAllByText('Caixinha Reserva')).toHaveLength(2)
    expect(screen.getByText('Caixinha Viagem (encerrada)')).toBeInTheDocument()
    expect(screen.getByText('Total')).toBeInTheDocument()
    expect(screen.queryByText(/O ano ainda não terminou/)).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Imprimir ou salvar PDF' }))
    expect(printSpy).toHaveBeenCalledTimes(1)
  })

  it('shows incomplete-year warning and empty savings message when applicable', async () => {
    mockUseAccounts.mockReturnValue({ data: [activeAccount] })
    mockApi.mockResolvedValue({
      ...baseReport,
      year: 2027,
      complete: false,
      savings: {
        boxes: [],
        balance_start: { amount: '0.00', currency: 'BRL' },
        balance_end: { amount: '0.00', currency: 'BRL' },
        yielded: { amount: '0.00', currency: 'BRL' },
      },
    })

    renderPage()

    expect(await screen.findByText(/O ano ainda não terminou: os valores de 31\/12\/2027/)).toBeInTheDocument()
    expect(screen.getByText('Nenhum rendimento em 2027.')).toBeInTheDocument()
  })

  it('switches calendar year and account when user changes selectors', async () => {
    mockUseAccounts.mockReturnValue({ data: [closedAccount, activeAccount] })
    mockApi.mockImplementation(async (_method: unknown, path: unknown) => {
      const url = String(path)
      const acc = url.includes('acc-2') ? closedAccount : activeAccount
      const match = url.match(/year=(\d+)/)
      const yr = match ? Number(match[1]) : 2026
      return {
        ...baseReport,
        year: yr,
        account: { branch: acc.branch, number: acc.number },
      }
    })

    renderPage()
    await screen.findByText(/Ag\. 0001 · Conta 12345-6/)

    const yearSelect = screen.getByLabelText('Ano') as HTMLSelectElement
    const options = Array.from(yearSelect.options).map((o) => Number(o.value))
    const targetYear = options[1]
    fireEvent.change(yearSelect, { target: { value: String(targetYear) } })

    await waitFor(() =>
      expect(mockApi).toHaveBeenCalledWith('GET', `/v1/accounts/acc-1/tax-report?year=${targetYear}`),
    )

    const accountSelect = screen.getByLabelText('Conta')
    fireEvent.change(accountSelect, { target: { value: 'acc-2' } })

    await waitFor(() =>
      expect(mockApi).toHaveBeenCalledWith('GET', `/v1/accounts/acc-2/tax-report?year=${targetYear}`),
    )
    expect(await screen.findByText(/Ag\. 0001 · Conta 99999-0/)).toBeInTheDocument()
  })

  it('renders an alert when loading the tax report fails', async () => {
    mockUseAccounts.mockReturnValue({ data: [activeAccount] })
    mockApi.mockRejectedValue(new ApiError(503, 'UNAVAILABLE', 'Serviço indisponível'))

    renderPage()

    expect(await screen.findByRole('alert')).toHaveTextContent('Não foi possível concluir (UNAVAILABLE).')
  })
})
