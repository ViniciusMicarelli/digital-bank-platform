import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api'
import { SettingsPage } from './Settings'

const mockApi = vi.fn()
const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
const restoreClipboard = () => {
  if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
  else delete (navigator as { clipboard?: unknown }).clipboard
}
const mockStepUp = vi.fn()
const mockLogout = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return {
    ...actual,
    api: (...args: unknown[]) => mockApi(...args),
    logout: () => mockLogout(),
  }
})

vi.mock('../app/queries', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../app/queries')>()
  return {
    ...actual,
    useProfile: () => ({
      data: {
        full_name: 'Ana Souza',
        cpf: '123.456.789-00',
        phone: '(11) 99999-0000',
        kyc_status: 'APPROVED',
        address: { street: 'Rua das Flores', number: '100', city: 'São Paulo', state: 'SP' },
      },
    }),
    useAccount: () => ({ id: 'acc-1', branch: '0001', number: '12345-6', status: 'ACTIVE' }),
  }
})

vi.mock('../components/StepUp', () => ({
  useStepUp: () => ({
    confirm: () => mockStepUp(),
    modal: null,
  }),
}))

vi.mock('../lib/actionTiming', () => ({
  withMinDuration: <T,>(p: Promise<T>) => p,
}))

function renderSettings() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <SettingsPage />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('SettingsPage LGPD protection indicator', () => {
  beforeEach(() => {
    mockApi.mockImplementation((_method: string, path: string) => {
      if (path === '/v1/me/sessions') return Promise.resolve({ sessions: [] })
      if (path === '/v1/accounts/acc-1/limits') {
        return Promise.resolve({
          limits: { per_transaction: '1000.00', daily: '5000.00', nightly: '1000.00' },
          used: { daily: '0.00', nightly: '0.00' },
        })
      }
      if (path === '/v1/me/data-export') return Promise.resolve({ profile: { full_name: 'Ana Souza' } })
      return Promise.resolve({})
    })
    mockStepUp.mockResolvedValue('stepup-token')
  })

  afterEach(() => {
    cleanup()
    mockApi.mockReset()
    mockStepUp.mockReset()
    mockLogout.mockReset()
  })

  it('shows the dedicated key protection status in the LGPD panel without exposing secrets', () => {
    renderSettings()

    const status = screen.getByRole('status', { name: 'Status de proteção LGPD' })
    expect(status).toHaveTextContent('Dados pessoais protegidos por chave dedicada')
    expect(screen.getByText('Proteção ativa')).toBeInTheDocument()

    // Ensure no raw key material, KEK/DEK values, or secrets are rendered.
    const text = status.textContent ?? ''
    expect(text).not.toMatch(/BEGIN|PRIVATE KEY|AES-|kms:|arn:|dek|kek|secret=/i)
  })

  it('keeps the LGPD data export action working alongside the protection indicator', async () => {
    const createObjectURL = vi.fn(() => 'blob:mock-url')
    const revokeObjectURL = vi.fn()
    vi.stubGlobal('URL', { createObjectURL, revokeObjectURL })
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    try {
      renderSettings()
      fireEvent.click(screen.getByRole('button', { name: 'Baixar meus dados' }))

      await waitFor(() => {
        expect(mockStepUp).toHaveBeenCalledTimes(1)
        expect(mockApi).toHaveBeenCalledWith('POST', '/v1/me/data-export', { stepUp: 'stepup-token' })
      })
      expect(createObjectURL).toHaveBeenCalledTimes(1)
      expect(clickSpy).toHaveBeenCalledTimes(1)
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:mock-url')
    } finally {
      clickSpy.mockRestore()
      vi.unstubAllGlobals()
    }
  })
})

describe('SettingsPage account closure flow', () => {
  beforeEach(() => {
    mockStepUp.mockResolvedValue('stepup-token')
    mockLogout.mockResolvedValue(undefined)
  })

  afterEach(() => {
    cleanup()
    mockApi.mockReset()
    mockStepUp.mockReset()
    mockLogout.mockReset()
  })

  it('completes account closure, shows will_cancel summary, and ends session', async () => {
    mockApi.mockImplementation((method: string, path: string) => {
      if (path === '/v1/me/sessions') return Promise.resolve({ sessions: [] })
      if (path === '/v1/accounts/acc-1/limits') {
        return Promise.resolve({
          limits: { per_transaction: '1000.00', daily: '5000.00', nightly: '1000.00' },
          used: { daily: '0.00', nightly: '0.00' },
        })
      }
      if (method === 'GET' && path === '/v1/accounts/me/closure-eligibility') {
        return Promise.resolve({
          account_id: 'acc-1',
          status: 'ACTIVE',
          can_close: true,
          blockers: [],
          will_cancel: { pix_schedules: 2, boleto_schedules: 1, pix_automatico: 1, empty_savings_boxes: 3 },
        })
      }
      if (method === 'POST' && path === '/v1/accounts/me/close') {
        return Promise.resolve({ id: 'acc-1', status: 'CLOSED' })
      }
      return Promise.resolve({})
    })

    renderSettings()
    fireEvent.click(screen.getByRole('button', { name: 'Encerrar minha conta' }))

    await waitFor(() => {
      expect(screen.getByText(/2 Pix agendados, 1 boleto agendado, 1 autorização de Pix Automático, 3 caixinhas vazias/)).toBeInTheDocument()
    })

    fireEvent.change(screen.getByLabelText('Por que você está saindo? (opcional)'), { target: { value: 'Não uso mais' } })
    fireEvent.click(screen.getByRole('button', { name: 'Encerrar definitivamente' }))

    await waitFor(() => {
      expect(screen.getByText('Sua conta foi encerrada e sua sessão será finalizada.')).toBeInTheDocument()
    }, { timeout: 3000 })

    const closeCall = mockApi.mock.calls.find(([m, p]) => m === 'POST' && p === '/v1/accounts/me/close')
    expect(closeCall?.[2]).toMatchObject({
      body: { reason: 'Não uso mais' },
      stepUp: 'stepup-token',
      idempotent: expect.any(String),
    })

    fireEvent.click(screen.getByRole('button', { name: 'Ir para o login' }))
    expect(mockLogout).toHaveBeenCalledTimes(1)
  })

  it('displays blockers with resolution links and hides link for non-routable blockers', async () => {
    mockApi.mockImplementation((method: string, path: string) => {
      if (path === '/v1/me/sessions') return Promise.resolve({ sessions: [] })
      if (path === '/v1/accounts/acc-1/limits') {
        return Promise.resolve({
          limits: { per_transaction: '1000.00', daily: '5000.00', nightly: '1000.00' },
          used: { daily: '0.00', nightly: '0.00' },
        })
      }
      if (method === 'GET' && path === '/v1/accounts/me/closure-eligibility') {
        return Promise.resolve({
          account_id: 'acc-1',
          status: 'ACTIVE',
          can_close: false,
          blockers: [
            { code: 'BALANCE', amount: { amount: '25.50', currency: 'BRL' } },
            { code: 'UNPAID_INVOICE', amount: { amount: '120.00', currency: 'BRL' } },
            { code: 'ACCOUNT_BLOCKED', reason: 'Suspeita de fraude' },
          ],
          will_cancel: { pix_schedules: 0, boleto_schedules: 0, pix_automatico: 0, empty_savings_boxes: 0 },
        })
      }
      return Promise.resolve({})
    })

    renderSettings()
    fireEvent.click(screen.getByRole('button', { name: 'Encerrar minha conta' }))

    await waitFor(() => {
      expect(screen.getByText('Antes de encerrar, resolva:')).toBeInTheDocument()
    })
    expect(screen.getByText(/25,50/)).toBeInTheDocument()
    expect(screen.getByText(/120,00/)).toBeInTheDocument()
    expect(screen.getByText('A conta está bloqueada')).toBeInTheDocument()
    expect(screen.getByText(/Suspeita de fraude/)).toBeInTheDocument()

    const links = screen.getAllByRole('link', { name: 'Resolver' })
    expect(links).toHaveLength(2)
    expect(links[0]).toHaveAttribute('href', '/pix?aba=enviar')
    expect(links[1]).toHaveAttribute('href', '/credito')
  })

  it('keeps Idempotency-Key on uncertain failure and rotates on definitive error', async () => {
    let closeAttempt = 0
    mockApi.mockImplementation((method: string, path: string) => {
      if (path === '/v1/me/sessions') return Promise.resolve({ sessions: [] })
      if (path === '/v1/accounts/acc-1/limits') {
        return Promise.resolve({
          limits: { per_transaction: '1000.00', daily: '5000.00', nightly: '1000.00' },
          used: { daily: '0.00', nightly: '0.00' },
        })
      }
      if (method === 'GET' && path === '/v1/accounts/me/closure-eligibility') {
        return Promise.resolve({
          account_id: 'acc-1',
          status: 'ACTIVE',
          can_close: true,
          blockers: [],
          will_cancel: { pix_schedules: 0, boleto_schedules: 0, pix_automatico: 0, empty_savings_boxes: 0 },
        })
      }
      if (method === 'POST' && path === '/v1/accounts/me/close') {
        closeAttempt += 1
        if (closeAttempt === 1) return Promise.reject(new ApiError(503, 'RETRY_LATER', 'unavailable'))
        if (closeAttempt === 2) return Promise.reject(new ApiError(409, 'CLOSURE_BLOCKED', 'blocked'))
        return Promise.resolve({ id: 'acc-1', status: 'CLOSED' })
      }
      return Promise.resolve({})
    })

    renderSettings()
    fireEvent.click(screen.getByRole('button', { name: 'Encerrar minha conta' }))

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Encerrar definitivamente' })).toBeInTheDocument()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Encerrar definitivamente' }))
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Tentar de novo' })).toBeInTheDocument()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    await waitFor(() => {
      expect(screen.getByText('Ainda há pendências antes de encerrar a conta.')).toBeInTheDocument()
    })

    fireEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    await waitFor(() => {
      expect(screen.getByText('Sua conta foi encerrada e sua sessão será finalizada.')).toBeInTheDocument()
    }, { timeout: 3000 })

    const closeCalls = mockApi.mock.calls.filter(([m, p]) => m === 'POST' && p === '/v1/accounts/me/close')
    expect(closeCalls).toHaveLength(3)
    const key1 = closeCalls[0][2].idempotent
    const key2 = closeCalls[1][2].idempotent
    const key3 = closeCalls[2][2].idempotent
    expect(key2).toBe(key1)
    expect(key3).not.toBe(key2)
  })
})

describe('SettingsPage account data copy', () => {
  afterEach(() => { cleanup(); mockApi.mockReset(); restoreClipboard() })

  it('copies agency and account number', async () => {
    mockApi.mockImplementation((_m: string, path: string) => {
      if (path === '/v1/me/sessions') return Promise.resolve({ sessions: [] })
      if (path === '/v1/accounts/acc-1/limits') {
        return Promise.resolve({ limits: { per_transaction: '1000.00', daily: '5000.00', nightly: '1000.00' }, used: { daily: '0.00', nightly: '0.00' } })
      }
      return Promise.resolve({})
    })
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    renderSettings()
    fireEvent.click(await screen.findByRole('button', { name: 'Copiar agência e conta' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('Ag. 0001 Conta 12345-6'))
  })
})
