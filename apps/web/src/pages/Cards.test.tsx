import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Card } from '@bank/core'
import { ApiError } from '../lib/api'
import { CardSecurityControlsPanel } from './Cards'

const mockApi = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return {
    ...actual,
    api: (...args: unknown[]) => mockApi(...args),
  }
})

function makeCard(overrides: Partial<Card> = {}): Card {
  return {
    id: 'card-1',
    kind: 'VIRTUAL',
    status: 'ACTIVE',
    status_reason: '',
    last4: '4321',
    holder_name: 'ANA SOUZA',
    expiry_month: 12,
    expiry_year: 2030,
    controls: { online: true, international: false, contactless: true },
    ...overrides,
  }
}

function renderPanel(card: Card = makeCard(), onChange = vi.fn()) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={qc}>
      <CardSecurityControlsPanel card={card} onChange={onChange} compromised={false} />
    </QueryClientProvider>,
  )
}

describe('CardSecurityControlsPanel', () => {
  afterEach(() => {
    cleanup()
  })

  beforeEach(() => {
    mockApi.mockReset()
  })

  it('renders accessible switches for all security controls and monthly limit input', () => {
    renderPanel()

    expect(screen.getByRole('switch', { name: 'Congelar Cartão' })).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByRole('switch', { name: 'Compras Online' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('switch', { name: 'Compras Internacionais' })).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByRole('switch', { name: 'Contactless' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByLabelText(/Limite Mensal/i)).toBeInTheDocument()
  })

  it('persists toggle changes via PATCH /v1/cards/{id}/controls and shows saving feedback', async () => {
    const onChange = vi.fn()
    mockApi.mockResolvedValue({
      frozen: true,
      allow_online: true,
      allow_international: false,
      allow_contactless: true,
      monthly_spend_limit_cents: null,
    })

    renderPanel(makeCard(), onChange)

    const freezeSwitch = screen.getByRole('switch', { name: 'Congelar Cartão' })
    freezeSwitch.focus()
    fireEvent.click(freezeSwitch)

    await waitFor(() => {
      expect(mockApi).toHaveBeenCalledWith('PATCH', '/v1/cards/card-1/controls', {
        body: { frozen: true },
      })
    })
    expect(await screen.findByRole('status')).toHaveTextContent('Controles salvos.')
    expect(freezeSwitch).toHaveAttribute('aria-checked', 'true')
    expect(onChange).toHaveBeenCalledTimes(1)
  })

  it('saves and removes monthly_spend_limit_cents via PATCH /v1/cards/{id}/controls', async () => {
    mockApi.mockResolvedValue({
      frozen: false,
      allow_online: true,
      allow_international: false,
      allow_contactless: true,
      monthly_spend_limit_cents: 150050,
    })

    renderPanel()

    const input = screen.getByLabelText(/Limite Mensal/i)
    fireEvent.change(input, { target: { value: '1500,50' } })
    fireEvent.click(screen.getByRole('button', { name: 'Salvar limite' }))

    await waitFor(() => {
      expect(mockApi).toHaveBeenCalledWith('PATCH', '/v1/cards/card-1/controls', {
        body: { monthly_spend_limit_cents: 150050 },
      })
    })
    expect(await screen.findByRole('status')).toHaveTextContent('Controles salvos.')

    mockApi.mockResolvedValueOnce({
      frozen: false,
      allow_online: true,
      allow_international: false,
      allow_contactless: true,
      monthly_spend_limit_cents: 0,
    })
    fireEvent.click(screen.getByRole('button', { name: 'Remover limite' }))

    await waitFor(() => {
      expect(mockApi).toHaveBeenCalledWith('PATCH', '/v1/cards/card-1/controls', {
        body: { monthly_spend_limit_cents: 0 },
      })
    })
    expect(screen.queryByText('R$ 0,00')).not.toBeInTheDocument()
    expect(screen.getByText(/Sem limite próprio/i)).toBeVisible()
  })

  it('treats monthly_spend_limit_cents: 0 from the card payload as no limit', () => {
    renderPanel(makeCard({ monthly_spend_limit_cents: 0 }))

    expect(screen.queryByText('R$ 0,00')).not.toBeInTheDocument()
    expect(screen.getByText(/Sem limite próprio/i)).toBeVisible()
    expect(screen.getByLabelText(/Limite Mensal/i)).toHaveValue('')
    expect(screen.queryByRole('button', { name: 'Remover limite' })).not.toBeInTheDocument()
  })

  it('preserves limitInput if removing the monthly limit fails and disables freeze when spent', async () => {
    mockApi.mockRejectedValueOnce(new ApiError(500, 'INTERNAL', 'Erro ao remover limite'))

    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })}>
        <CardSecurityControlsPanel
          card={makeCard({ monthly_spend_limit_cents: 50000 })}
          onChange={vi.fn()}
          compromised={false}
          spent={true}
        />
      </QueryClientProvider>,
    )

    expect(screen.getByRole('switch', { name: 'Congelar Cartão' })).toBeDisabled()

    const input = screen.getByLabelText(/Limite Mensal/i)
    expect(input).toHaveValue('500,00')

    fireEvent.click(screen.getByRole('button', { name: 'Remover limite' }))

    await waitFor(() => {
      expect(screen.getByRole('alert')).toBeVisible()
    })
    expect(input).toHaveValue('500,00')
  })

  it('shows a clear error message and reverts the toggle state when PATCH fails', async () => {
    mockApi.mockRejectedValue(new ApiError(500, 'INTERNAL', 'Falha ao atualizar controles'))

    renderPanel()

    const onlineSwitch = screen.getByRole('switch', { name: 'Compras Online' })
    expect(onlineSwitch).toHaveAttribute('aria-checked', 'true')

    fireEvent.click(onlineSwitch)

    await waitFor(() => {
      expect(screen.getByRole('alert')).toBeVisible()
    })
    expect(onlineSwitch).toHaveAttribute('aria-checked', 'true')
    expect(screen.queryByText('Controles salvos.')).not.toBeInTheDocument()
  })
})
