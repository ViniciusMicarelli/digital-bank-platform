import { api } from './client'
import {
  fetchConsentApps,
  fetchConsentEvents,
  fetchConsents,
  filterConsents,
  grantConsent,
  revokeConsent,
  validateGrantInput,
  type Consent,
} from './consents'

jest.mock('./client', () => ({
  api: jest.fn(),
}))

jest.mock('expo-crypto', () => ({
  randomUUID: jest.fn(() => 'uuid-test-123'),
}))

const mockApi = api as jest.MockedFunction<typeof api>

const sampleConsents: Consent[] = [
  {
    id: 'c1',
    app: { id: 'app-1', name: 'App Finanças', simulated: true },
    account_id: 'acc-1',
    scopes: ['BALANCE', 'STATEMENT'],
    status: 'ACTIVE',
    created_at: '2026-12-20T10:00:00Z',
    expires_at: '2027-01-19T10:00:00Z',
    revoked_at: null,
    last_access_at: null,
    access_count: 1,
    simulated: true,
  },
  {
    id: 'c2',
    app: { id: 'app-2', name: 'App Impostos', simulated: true },
    account_id: 'acc-1',
    scopes: ['BALANCE'],
    status: 'REVOKED',
    created_at: '2026-12-10T10:00:00Z',
    expires_at: '2027-01-09T10:00:00Z',
    revoked_at: '2026-12-15T10:00:00Z',
    last_access_at: null,
    access_count: 0,
    simulated: true,
  },
]

beforeEach(() => {
  mockApi.mockReset()
})

describe('mobile consents helpers', () => {
  it('filters consents by status', () => {
    expect(filterConsents(sampleConsents, 'ALL')).toHaveLength(2)
    expect(filterConsents(sampleConsents, 'ACTIVE').map((c) => c.id)).toEqual(['c1'])
    expect(filterConsents(sampleConsents, 'REVOKED').map((c) => c.id)).toEqual(['c2'])
    expect(filterConsents(sampleConsents, 'EXPIRED')).toHaveLength(0)
  })

  it('validates grant input bounds and required fields', () => {
    expect(validateGrantInput({ appId: '', accountId: 'acc-1', scopes: ['BALANCE'], expiresInDays: 30 })).toBe('Selecione um aplicativo.')
    expect(validateGrantInput({ appId: 'app-1', accountId: '', scopes: ['BALANCE'], expiresInDays: 30 })).toBe('Nenhuma conta disponível.')
    expect(validateGrantInput({ appId: 'app-1', accountId: 'acc-1', scopes: ['BALANCE'], expiresInDays: 0 })).toBe('O prazo deve ser entre 1 e 90 dias.')
    expect(validateGrantInput({ appId: 'app-1', accountId: 'acc-1', scopes: ['BALANCE'], expiresInDays: 91 })).toBe('O prazo deve ser entre 1 e 90 dias.')
    expect(validateGrantInput({ appId: 'app-1', accountId: 'acc-1', scopes: [], expiresInDays: 30 })).toBe('Selecione pelo menos uma permissão.')
    expect(validateGrantInput({ appId: 'app-1', accountId: 'acc-1', scopes: ['BALANCE'], expiresInDays: 30 })).toBeNull()
  })

  it('lists consents, apps and events from backend endpoints', async () => {
    mockApi
      .mockResolvedValueOnce({ consents: sampleConsents })
      .mockResolvedValueOnce({ apps: [{ id: 'app-1', name: 'App Finanças', description: 'Simulado', scopes: ['BALANCE'], simulated: true }] })
      .mockResolvedValueOnce({ events: [{ seq: 1, action: 'GRANTED', at: '2026-12-20T10:00:00Z' }] })

    expect(await fetchConsents()).toHaveLength(2)
    expect(await fetchConsentApps()).toHaveLength(1)
    expect(await fetchConsentEvents('c1')).toHaveLength(1)

    expect(mockApi).toHaveBeenNthCalledWith(1, 'GET', '/v1/consents')
    expect(mockApi).toHaveBeenNthCalledWith(2, 'GET', '/v1/consent-apps')
    expect(mockApi).toHaveBeenNthCalledWith(3, 'GET', '/v1/consents/c1/events')
  })

  it('grants consent with stepUp token and idempotency key', async () => {
    mockApi.mockResolvedValueOnce({ ...sampleConsents[0], token: 'sim_tok_123' })
    const created = await grantConsent(
      { appId: 'app-1', accountId: 'acc-1', scopes: ['BALANCE', 'CARDS_MASKED'], expiresInDays: 30 },
      'stepup-token-abc',
    )
    expect(created.token).toBe('sim_tok_123')
    expect(mockApi).toHaveBeenCalledWith('POST', '/v1/consents', {
      body: {
        app_id: 'app-1',
        account_id: 'acc-1',
        scopes: ['BALANCE', 'CARDS_MASKED'],
        expires_in_days: 30,
      },
      stepUp: 'stepup-token-abc',
      idempotent: expect.any(String),
    })
  })

  it('revokes consent with idempotency key', async () => {
    mockApi.mockResolvedValueOnce({ ...sampleConsents[0], status: 'REVOKED' })
    const revoked = await revokeConsent('c1')
    expect(revoked.status).toBe('REVOKED')
    expect(mockApi).toHaveBeenCalledWith('POST', '/v1/consents/c1/revoke', {
      idempotent: expect.any(String),
    })
  })
})
