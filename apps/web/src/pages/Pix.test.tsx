import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PixPage } from './Pix'

const mockApi = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return { ...actual, api: (...args: unknown[]) => mockApi(...args) }
})
vi.mock('../app/queries', () => ({ useAccount: () => ({ id: 'acc-1', status: 'ACTIVE' }) }))

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.search}</output>
}

function renderAt(url: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[url]}><PixPage /><Where /></MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  mockApi.mockReset()
  mockApi.mockResolvedValue({ keys: [], transfers: [], contestations: [], contacts: [] })
})
afterEach(cleanup)

describe('PixPage tabs (?aba=)', () => {
  it('an invalid ?aba= falls to the first tab and the URL is rewritten', async () => {
    renderAt('/pix?aba=invalida')
    const first = await screen.findByRole('tab', { name: 'Enviar' })
    expect(first).toHaveAttribute('aria-selected', 'true')
    expect(screen.getAllByRole('tab', { selected: true })).toHaveLength(1)
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('?aba=enviar'))
  })

  it('a missing ?aba= also opens the first tab', async () => {
    renderAt('/pix')
    expect(await screen.findByRole('tab', { name: 'Enviar', selected: true })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('?aba=enviar'))
  })

  it('a valid ?aba= is kept', async () => {
    renderAt('/pix?aba=historico')
    expect(await screen.findByRole('tab', { name: 'Histórico', selected: true })).toBeInTheDocument()
    expect(screen.getByTestId('where')).toHaveTextContent('?aba=historico')
  })

  it.each(['invalida', 'enviar', 'chaves', 'contestacoes'])('with ?aba=%s exactly one tab has tabIndex 0', async (aba) => {
    renderAt(`/pix?aba=${aba}`)
    await screen.findAllByRole('tab')
    const zero = screen.getAllByRole('tab').filter((t) => t.getAttribute('tabindex') === '0')
    expect(zero).toHaveLength(1)
    expect(zero[0]).toHaveAttribute('aria-selected', 'true')
  })

  it.each(['invalida', 'cobrar', 'contestacoes'])('with ?aba=%s every tab controls an existing tabpanel named by the selected tab', async (aba) => {
    renderAt(`/pix?aba=${aba}`)
    const tabs = await screen.findAllByRole('tab')
    const panel = screen.getByRole('tabpanel')
    expect(document.querySelectorAll('[role="tabpanel"]')).toHaveLength(1)
    for (const tab of tabs) expect(document.getElementById(tab.getAttribute('aria-controls')!)).toBe(panel)
    const selected = screen.getByRole('tab', { selected: true })
    expect(panel).toHaveAttribute('aria-labelledby', selected.id)
    expect(panel).toHaveAccessibleName(selected.textContent!)
  })

  it('regression of panelId: the tabs point at the "pix-tabpanel" id, each tab has its own id and the panel is labelled by the selected one', async () => {
    renderAt('/pix?aba=chaves')
    const tabs = await screen.findAllByRole('tab')
    const panel = screen.getByRole('tabpanel')
    expect(panel.id).toBe('pix-tabpanel')
    for (const tab of tabs) expect(tab).toHaveAttribute('aria-controls', 'pix-tabpanel')
    expect(tabs.map((t) => t.id)).toEqual(['enviar', 'cobrar', 'pagar', 'chaves', 'historico', 'contestacoes'].map((id) => `pix-tabpanel-tab-${id}`))
    expect(panel).toHaveAttribute('aria-labelledby', 'pix-tabpanel-tab-chaves')
  })

  it('changing tab keeps the wiring, moves aria-labelledby and keeps the other URL parameters (mergeParams)', async () => {
    renderAt('/pix?aba=enviar&ref=campanha')
    fireEvent.click(await screen.findByRole('tab', { name: 'Histórico' }))
    await waitFor(() => expect(screen.getByRole('tab', { name: 'Histórico', selected: true })).toBeInTheDocument())
    expect(screen.getByTestId('where').textContent).toContain('aba=historico')
    expect(screen.getByTestId('where').textContent).toContain('ref=campanha')
    const panel = screen.getByRole('tabpanel')
    expect(document.querySelectorAll('[role="tabpanel"]')).toHaveLength(1)
    expect(panel).toHaveAttribute('aria-labelledby', 'pix-tabpanel-tab-historico')
    for (const tab of screen.getAllByRole('tab')) expect(tab).toHaveAttribute('aria-controls', panel.id)
  })

  it('clicking and the arrow keys change the tab and keep one tabIndex 0 (keyboard of #37)', async () => {
    renderAt('/pix?aba=invalida')
    const first = await screen.findByRole('tab', { name: 'Enviar' })
    first.focus()
    fireEvent.keyDown(screen.getByRole('tablist'), { key: 'ArrowRight' })
    await waitFor(() => expect(screen.getByRole('tab', { name: 'Cobrar', selected: true })).toHaveFocus())
    expect(screen.getByTestId('where')).toHaveTextContent('?aba=cobrar')
    expect(screen.getAllByRole('tab').filter((t) => t.getAttribute('tabindex') === '0')).toHaveLength(1)
    fireEvent.keyDown(screen.getByRole('tablist'), { key: 'End' })
    await waitFor(() => expect(screen.getByRole('tab', { name: 'Contestações', selected: true })).toHaveFocus())
  })
})
