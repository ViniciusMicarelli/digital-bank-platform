import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { NotificationsPage } from './Notifications'

const mockApi = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return { ...actual, api: (...args: unknown[]) => mockApi(...args) }
})

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(<QueryClientProvider client={client}><NotificationsPage /></QueryClientProvider>)
}

const isList = (args: unknown[]) => String(args[1]).startsWith('/v1/notifications?')
const prefs = { push: true, email: false }
const item = { id: 'n1', category: 'PIX', title: 'Pix recebido', body: 'R$ 1,00', occurred_at: '2026-12-01T10:00:00Z', read: false }

beforeEach(() => mockApi.mockReset())
afterEach(cleanup)

describe('NotificationsPage list states', () => {
  it('an empty list shows the empty text and no filters', async () => {
    mockApi.mockImplementation(async (...args: unknown[]) =>
      isList(args) ? { notifications: [], unread_count: 0 } : prefs)
    renderPage()
    expect(await screen.findByText('Nenhuma notificação ainda.')).toBeInTheDocument()
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('a 503 shows the message and a retry button that loads the list', async () => {
    let fail = true
    mockApi.mockImplementation(async (...args: unknown[]) => {
      if (!isList(args)) return prefs
      if (fail) throw new ApiError(503, 'UNAVAILABLE', 'indisponível')
      return { notifications: [item], unread_count: 1 }
    })
    renderPage()
    expect(await screen.findByRole('alert')).toHaveTextContent('Não foi possível carregar as notificações.')
    expect(screen.queryByText('Nenhuma notificação ainda.')).not.toBeInTheDocument()
    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    expect(await screen.findByText('Pix recebido')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
  })

  it('the tabs of a loaded list control the one tabpanel that holds the list', async () => {
    mockApi.mockImplementation(async (...args: unknown[]) =>
      isList(args) ? { notifications: [item], unread_count: 1 } : prefs)
    renderPage()
    await screen.findByText('Pix recebido')
    const panel = screen.getByRole('tabpanel')
    expect(panel).toHaveTextContent('Pix recebido')
    for (const tab of screen.getAllByRole('tab')) expect(tab).toHaveAttribute('aria-controls', panel.id)
    expect(panel).toHaveAccessibleName('Todas')
    expect(screen.getAllByRole('tab').filter((t) => t.getAttribute('tabindex') === '0')).toHaveLength(1)
  })

  it('regression of panelId: ids are fixed, and choosing a category moves aria-labelledby without breaking aria-controls', async () => {
    const card = { id: 'n2', category: 'CARD', title: 'Cartão bloqueado', body: 'x', occurred_at: '2026-12-01T11:00:00Z', read: true }
    mockApi.mockImplementation(async (...args: unknown[]) =>
      isList(args) ? { notifications: [item, card], unread_count: 1 } : prefs)
    renderPage()
    await screen.findByText('Pix recebido')
    const tabs = screen.getAllByRole('tab')
    expect(tabs.map((t) => t.textContent)).toEqual(['Todas', 'Pix', 'Cartão'])
    expect(screen.getByRole('tabpanel').id).toBe('notifications-tabpanel')
    expect(tabs.map((t) => t.id)).toEqual(['ALL', 'PIX', 'CARD'].map((id) => `notifications-tabpanel-tab-${id}`))
    for (const tab of tabs) expect(tab).toHaveAttribute('aria-controls', 'notifications-tabpanel')
    fireEvent.click(screen.getByRole('tab', { name: 'Cartão' }))
    const panel = screen.getByRole('tabpanel')
    expect(document.querySelectorAll('[role="tabpanel"]')).toHaveLength(1)
    expect(panel).toHaveAccessibleName('Cartão')
    expect(panel).toHaveTextContent('Cartão bloqueado')
    expect(panel).not.toHaveTextContent('Pix recebido')
    expect(panel).toHaveAttribute('aria-labelledby', screen.getByRole('tab', { name: 'Cartão', selected: true }).id)
  })

  it('a filter that leaves nothing keeps the one tabpanel (the empty message is inside it)', async () => {
    mockApi.mockImplementation(async (...args: unknown[]) =>
      isList(args) ? { notifications: [{ ...item, read: true }], unread_count: 0 } : prefs)
    renderPage()
    await screen.findByText('Pix recebido')
    fireEvent.click(screen.getByRole('button', { name: /Só não lidas/ }))
    const panel = await screen.findByRole('tabpanel')
    expect(panel).toHaveTextContent('Nenhuma notificação com esses filtros')
    for (const tab of screen.getAllByRole('tab')) expect(tab).toHaveAttribute('aria-controls', panel.id)
  })
})
