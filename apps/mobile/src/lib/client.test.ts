import * as SecureStore from 'expo-secure-store'
import { ApiError, createSubmissionKey } from '@bank/core'
import { api, apiURL, client, restoreSession } from './client'

jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'when-unlocked-this-device-only',
  getItemAsync: jest.fn(async () => null),
  setItemAsync: jest.fn(async () => undefined),
  deleteItemAsync: jest.fn(async () => undefined),
}))

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })
const store = SecureStore as jest.Mocked<typeof SecureStore>
const original = global.fetch

afterEach(() => {
  global.fetch = original
  jest.clearAllMocks()
  delete process.env.EXPO_PUBLIC_API_URL
})

describe('apiURL', () => {
  it('uses EXPO_PUBLIC_API_URL when set', () => {
    process.env.EXPO_PUBLIC_API_URL = 'https://api.example.test'
    expect(apiURL()).toBe('https://api.example.test')
  })
  it('falls back to a local gateway, never an empty string', () => {
    expect(apiURL()).toMatch(/^http:\/\//)
  })
})

describe('restoreSession', () => {
  it('loads the refresh token from the Keychain/Keystore', async () => {
    store.getItemAsync.mockResolvedValueOnce('saved-refresh')
    await restoreSession()
    expect(store.getItemAsync).toHaveBeenCalledWith('db.refresh')
    expect(client.hasSession()).toBe(true)
  })
  it('no saved token means no session', async () => {
    store.getItemAsync.mockResolvedValueOnce(null)
    await restoreSession()
    expect(client.hasSession()).toBe(false)
  })
})

describe('401 clears the session', () => {
  it('removes the refresh token from secure storage when the API keeps answering 401', async () => {
    client.restore('r1')
    global.fetch = jest.fn(async (input: RequestInfo | URL) =>
      String(input).endsWith('/v1/auth/refresh') ? json(200, { access_token: 'a2', refresh_token: 'r2' }) : json(401, { error: { code: 'UNAUTHENTICATED' } }),
    ) as typeof fetch
    await expect(api('GET', '/v1/accounts')).rejects.toBeInstanceOf(ApiError)
    expect(client.hasSession()).toBe(false)
    expect(store.deleteItemAsync).toHaveBeenCalledWith('db.refresh')
  })

  it('saves the rotated refresh token with the device-only keychain option', async () => {
    client.restore('r1')
    global.fetch = jest.fn(async (input: RequestInfo | URL) =>
      String(input).endsWith('/v1/auth/refresh') ? json(200, { access_token: 'a2', refresh_token: 'r2' }) : json(200, { accounts: [] }),
    ) as typeof fetch
    await api('GET', '/v1/accounts')
    expect(store.setItemAsync).toHaveBeenCalledWith('db.refresh', 'r2', { keychainAccessible: 'when-unlocked-this-device-only' })
  })

  it('keeps the session when the gateway is down (503 on refresh)', async () => {
    client.restore('r1')
    global.fetch = jest.fn(async () => json(503, {})) as typeof fetch
    await expect(api('GET', '/v1/accounts')).rejects.toBeInstanceOf(ApiError)
    expect(client.hasSession()).toBe(true)
    expect(store.deleteItemAsync).not.toHaveBeenCalled()
  })
})

describe('retry keeps the same Idempotency-Key', () => {
  it('after a refresh the repeated request carries the same key', async () => {
    client.restore('r1')
    const keys: (string | undefined)[] = []
    let calls = 0
    global.fetch = jest.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input).endsWith('/v1/auth/refresh')) return json(200, { access_token: 'a2', refresh_token: 'r2' })
      keys.push((init?.headers as Record<string, string>)['Idempotency-Key'])
      return ++calls === 1 ? json(401, {}) : json(200, { ok: true })
    }) as typeof fetch
    await expect(api('POST', '/v1/pix/transfers', { idempotent: 'k-1', body: { amount: '1.00' } })).resolves.toEqual({ ok: true })
    expect(keys).toEqual(['k-1', 'k-1'])
  })

  it('a user retry after an error reuses the key; a changed amount gets a new one', () => {
    let n = 0
    const keys = createSubmissionKey(() => `key-${++n}`)
    const first = keys.forSubmission('pix:maria:10.00')
    expect(keys.forSubmission('pix:maria:10.00')).toBe(first)
    expect(keys.forSubmission('pix:maria:20.00')).not.toBe(first)
    keys.reset()
    expect(keys.forSubmission('pix:maria:20.00')).toBe('key-3')
  })

  it('sends the key header only when asked', async () => {
    client.restore(null)
    const seen: Record<string, string>[] = []
    global.fetch = jest.fn(async (_u: RequestInfo | URL, init?: RequestInit) => {
      seen.push(init?.headers as Record<string, string>)
      return json(200, {})
    }) as typeof fetch
    await api('GET', '/v1/me')
    await api('POST', '/v1/x', { idempotent: true })
    expect('Idempotency-Key' in seen[0]).toBe(false)
    expect(seen[1]['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/)
  })
})
