import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SavingsPage } from './Savings'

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

const boxSummary = {
  total: { amount: '100.00', currency: 'BRL' },
  yielded: { amount: '1.50', currency: 'BRL' },
  boxes: [
    {
      id: 'box-1',
      name: 'Reserva',
      balance: { amount: '100.00', currency: 'BRL' },
      yielded: { amount: '1.50', currency: 'BRL' },
      annual_rate_bp: 1065,
    },
  ],
}

const boxDetail = {
  ...boxSummary.boxes[0],
  round_up: false,
  schedule: null,
  movements: [],
}

function renderSavings() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <SavingsPage />
    </QueryClientProvider>,
  )
}

describe('SavingsPage panelId', () => {
  beforeEach(() => {
    mockApi.mockImplementation(async (_method: string, path: string) =>
      path.endsWith('/savings') ? boxSummary : boxDetail)
  })

  afterEach(() => {
    cleanup()
    mockApi.mockReset()
  })

  it('wires savings move tabs to savings-move-tabpanel and updates aria-labelledby on tab change', async () => {
    renderSavings()
    const panel = await screen.findByRole('tabpanel')
    const tabs = screen.getAllByRole('tab')

    expect(panel.id).toBe('savings-move-tabpanel')
    expect(tabs.map((t) => t.id)).toEqual(['in', 'out'].map((id) => `savings-move-tabpanel-tab-${id}`))
    for (const tab of tabs) expect(tab).toHaveAttribute('aria-controls', 'savings-move-tabpanel')
    expect(panel).toHaveAttribute('aria-labelledby', 'savings-move-tabpanel-tab-in')
    expect(panel).toHaveAccessibleName('Guardar')

    fireEvent.click(screen.getByRole('tab', { name: 'Resgatar' }))
    expect(panel).toHaveAttribute('aria-labelledby', 'savings-move-tabpanel-tab-out')
    expect(panel).toHaveAccessibleName('Resgatar')
    for (const tab of screen.getAllByRole('tab')) expect(tab).toHaveAttribute('aria-controls', 'savings-move-tabpanel')
  })
})
