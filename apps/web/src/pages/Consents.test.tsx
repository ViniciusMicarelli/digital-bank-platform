import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { ConsentsPage, type Consent, type ConsentApp } from './Consents'

const mockApi = vi.fn()
const mockStepUp = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return {
    ...actual,
    api: (...args: unknown[]) => mockApi(...args),
    newIdempotencyKey: () => 'idem-test-key-1234',
  }
})

vi.mock('../components/StepUp', () => ({
  useStepUp: () => ({
    confirm: () => mockStepUp(),
    modal: null,
  }),
}))

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <ConsentsPage />
    </QueryClientProvider>,
  )
}

const sampleAccount = {
  id: 'acc-1',
  branch: '0001',
  number: '12345-6',
  status: 'ACTIVE',
  holder_name: 'Ana Silva',
}

const sampleApps: ConsentApp[] = [
  {
    id: 'app-poupamais',
    name: 'PoupaMais',
    description: 'Controle de metas de economia (simulado)',
    scopes: ['BALANCE', 'STATEMENT'],
    simulated: true,
  },
  {
    id: 'app-contasclaras',
    name: 'ContasClaras',
    description: 'Organizador de gastos e cartões (simulado)',
    scopes: ['BALANCE', 'STATEMENT', 'CARDS_MASKED'],
    simulated: true,
  },
]

const activeConsent: Consent = {
  id: 'con-1',
  app: { id: 'app-poupamais', name: 'PoupaMais', simulated: true },
  account_id: 'acc-1',
  scopes: ['BALANCE', 'STATEMENT'],
  status: 'ACTIVE',
  created_at: '2031-01-01T12:00:00Z',
  expires_at: '2031-01-31T12:00:00Z',
  revoked_at: null,
  last_access_at: null,
  access_count: 2,
  simulated: true,
}

const revokedConsent: Consent = {
  ...activeConsent,
  id: 'con-2',
  app: { id: 'app-contasclaras', name: 'ContasClaras', simulated: true },
  scopes: ['CARDS_MASKED'],
  status: 'REVOKED',
  revoked_at: '2031-01-05T10:00:00Z',
  access_count: 0,
}

beforeEach(() => {
  mockApi.mockReset()
  mockStepUp.mockReset()
  mockStepUp.mockResolvedValue('step-up-token-abc')
})

afterEach(cleanup)

describe('ConsentsPage (DB-W1-M1-FE)', () => {
  it('shows simulated notice and empty state when there are no consents', async () => {
    mockApi.mockImplementation(async (_m: string, path: string) => {
      if (path === '/v1/accounts') return { accounts: [sampleAccount] }
      if (path === '/v1/consents') return { consents: [] }
      return {}
    })
    renderPage()
    expect(await screen.findByText(/Nenhum consentimento cadastrado ainda/)).toBeInTheDocument()
    expect(screen.getByText(/Simulado:/)).toBeInTheDocument()
  })

  it('shows error state with retry button and recovers on retry', async () => {
    let fail = true
    mockApi.mockImplementation(async (_m: string, path: string) => {
      if (path === '/v1/accounts') return { accounts: [sampleAccount] }
      if (path === '/v1/consents') {
        if (fail) throw new ApiError(503, 'UNAVAILABLE', 'indisponível')
        return { consents: [activeConsent] }
      }
      return {}
    })
    renderPage()
    expect(await screen.findByRole('alert')).toHaveTextContent('Não foi possível carregar os consentimentos.')
    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    expect(await screen.findByText('PoupaMais')).toBeInTheDocument()
  })

  it('filters consents by status tab and displays events modal', async () => {
    mockApi.mockImplementation(async (_m: string, path: string) => {
      if (path === '/v1/accounts') return { accounts: [sampleAccount] }
      if (path === '/v1/consents') return { consents: [activeConsent, revokedConsent] }
      if (path === '/v1/consents/con-1/events') {
        return {
          events: [
            { seq: 2, action: 'ACCESS', scope: 'BALANCE', at: '2031-01-02T10:00:00Z' },
            { seq: 1, action: 'GRANTED', at: '2031-01-01T12:00:00Z' },
          ],
        }
      }
      return {}
    })

    renderPage()
    await screen.findByText('PoupaMais')
    expect(screen.getByText('ContasClaras')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: 'Revogados' }))
    expect(screen.queryByText('PoupaMais')).not.toBeInTheDocument()
    expect(screen.getByText('ContasClaras')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('tab', { name: 'Ativos' }))
    expect(screen.getByText('PoupaMais')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Histórico' }))
    expect(await screen.findByText(/Leitura realizada \(Saldo\)/)).toBeInTheDocument()
    expect(screen.getByText('Consentimento concedido')).toBeInTheDocument()
  })

  it('revokes an active consent immediately after confirmation', async () => {
    let list = [activeConsent]
    mockApi.mockImplementation(async (method: string, path: string) => {
      if (path === '/v1/accounts') return { accounts: [sampleAccount] }
      if (path === '/v1/consents') return { consents: list }
      if (method === 'POST' && path === '/v1/consents/con-1/revoke') {
        const updated: Consent = { ...activeConsent, status: 'REVOKED', revoked_at: '2031-01-03T12:00:00Z' }
        list = [updated]
        return updated
      }
      return {}
    })

    renderPage()
    await screen.findByText('PoupaMais')
    fireEvent.click(screen.getByRole('button', { name: 'Revogar' }))
    expect(await screen.findByText(/token de leitura deixa de funcionar imediatamente/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Confirmar revogação' }))

    await waitFor(() => {
      expect(mockApi).toHaveBeenCalledWith('POST', '/v1/consents/con-1/revoke', {
        idempotent: 'idem-test-key-1234',
      })
    })
    expect(await screen.findByText('Revogado')).toBeInTheDocument()
  })

  it('grants a new consent with step-up and shows the one-time mbc_ token', async () => {
    let list: Consent[] = []
    mockApi.mockImplementation(async (method: string, path: string) => {
      if (path === '/v1/accounts') return { accounts: [sampleAccount] }
      if (path === '/v1/consents' && method === 'GET') return { consents: list }
      if (path === '/v1/consent-apps') return { apps: sampleApps }
      if (method === 'POST' && path === '/v1/consents') {
        const created: Consent = { ...activeConsent, token: 'mbc_secret_once_123' }
        list = [created]
        return created
      }
      return {}
    })

    renderPage()
    await screen.findByText(/Nenhum consentimento cadastrado ainda/)

    fireEvent.click(screen.getByRole('button', { name: 'Compartilhar dados' }))
    await screen.findByText('PoupaMais — Controle de metas de economia (simulado)')
    fireEvent.click(screen.getByRole('button', { name: 'Autorizar' }))

    await waitFor(() => {
      expect(mockStepUp).toHaveBeenCalledTimes(1)
      expect(mockApi).toHaveBeenCalledWith('POST', '/v1/consents', {
        body: {
          app_id: 'app-poupamais',
          account_id: 'acc-1',
          scopes: ['BALANCE', 'STATEMENT'],
          expires_in_days: 30,
        },
        stepUp: 'step-up-token-abc',
        idempotent: 'idem-test-key-1234',
      })
    })

    expect(await screen.findByText('mbc_secret_once_123')).toBeInTheDocument()
  })
})
