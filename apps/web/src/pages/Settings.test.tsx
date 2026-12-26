import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SettingsPage } from './Settings'

const mockApi = vi.fn()
const mockStepUp = vi.fn()

vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return {
    ...actual,
    api: (...args: unknown[]) => mockApi(...args),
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
