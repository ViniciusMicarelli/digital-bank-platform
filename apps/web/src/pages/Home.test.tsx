import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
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
})
