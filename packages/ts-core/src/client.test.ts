import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, createClient, createSubmissionKey } from './client'

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })

describe('client', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('refreshes once on 401 and retries, saving the new refresh token', async () => {
    const saved: (string | null)[] = []
    const c = createClient({ baseURL: 'http://api', save: (t) => { saved.push(t) } })
    c.restore('r1')
    const calls: string[] = []
    let accounts = 0
    vi.stubGlobal('fetch', vi.fn(async (u: string, init: RequestInit) => {
      calls.push(`${init.method} ${u}`)
      if (u.endsWith('/v1/auth/refresh')) return json(200, { access_token: 'a2', refresh_token: 'r2' })
      accounts++
      return accounts === 1 && !(init.headers as Record<string, string>).Authorization?.includes('a2')
        ? json(401, { error: { code: 'UNAUTHENTICATED' } })
        : json(200, { accounts: [] })
    }))
    await expect(c.api('GET', '/v1/accounts')).resolves.toEqual({ accounts: [] })
    expect(saved).toEqual(['r2'])
    expect(calls.filter((x) => x.includes('refresh'))).toHaveLength(1)
  })

  it('reuses the caller-provided idempotency key when auth refresh retries a request', async () => {
    const c = createClient({ baseURL: 'http://api', save: () => {} })
    c.restore('r1')
    const keys: string[] = []
    let attempts = 0
    vi.stubGlobal('fetch', vi.fn(async (u: string, init: RequestInit) => {
      if (u.endsWith('/v1/auth/refresh')) return json(200, { access_token: 'a2', refresh_token: 'r2' })
      keys.push((init.headers as Record<string, string>)['Idempotency-Key'])
      attempts++
      return attempts === 1 ? json(401, {}) : json(200, { ok: true })
    }))

    await expect(c.api('POST', '/v1/payments', { idempotent: 'submission-key-1' })).resolves.toEqual({ ok: true })
    expect(keys).toEqual(['submission-key-1', 'submission-key-1'])
  })

  it('turns error envelopes into ApiError', async () => {
    const c = createClient({ baseURL: '', save: () => {} })
    vi.stubGlobal('fetch', vi.fn(async () => json(422, { error: { code: 'INSUFFICIENT_FUNDS', message: 'no' } })))
    const err = await c.api('POST', '/v1/x').catch((e) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err.code).toBe('INSUFFICIENT_FUNDS')
  })

  it('reuses a key for retries and creates a new key for changed or successful submissions', () => {
    let next = 0
    const keys = createSubmissionKey(() => `key-${++next}`)
    expect(keys.forSubmission('invoice:1:100')).toBe('key-1')
    expect(keys.forSubmission('invoice:1:100')).toBe('key-1')
    expect(keys.forSubmission('invoice:1:200')).toBe('key-2')
    keys.reset()
    expect(keys.forSubmission('invoice:1:200')).toBe('key-3')
  })

  it('sends the same submission key on retry and does not duplicate the action', async () => {
    const actionKeys: string[] = []
    const responses = new Map<string, unknown>()
    const c = createClient({ baseURL: '', save: () => {}, fetch: async (_url, init) => {
      const key = (init?.headers as Record<string, string>)['Idempotency-Key']
      actionKeys.push(key)
      if (!responses.has(key)) responses.set(key, { movement_id: 'movement-1' })
      return json(200, responses.get(key))
    } })
    const keys = createSubmissionKey(() => 'stable-submission-key')
    const key = keys.forSubmission('box-1:deposit:25.00')
    await expect(c.api('POST', '/deposit', { body: { amount: '25.00' }, idempotent: key })).resolves.toEqual({ movement_id: 'movement-1' })
    await expect(c.api('POST', '/deposit', { body: { amount: '25.00' }, idempotent: keys.forSubmission('box-1:deposit:25.00') })).resolves.toEqual({ movement_id: 'movement-1' })
    expect(actionKeys).toEqual(['stable-submission-key', 'stable-submission-key'])
    expect(responses.size).toBe(1)
  })

  it('keeps the session when the gateway is down during refresh', async () => {
    const saved: (string | null)[] = []
    const c = createClient({ baseURL: '', save: (t) => { saved.push(t) } })
    c.restore('r1')
    vi.stubGlobal('fetch', vi.fn(async () => json(503, {})))
    expect(await c.ensureAccess()).toBeNull()
    expect(c.hasSession()).toBe(true)
    expect(saved).toEqual([])
  })

  it('sends every call through the transport it is given, and never touches the global fetch', async () => {
    const global = vi.fn(async () => json(200, {}))
    vi.stubGlobal('fetch', global)
    const seen: string[] = []
    const c = createClient({ baseURL: '', save: () => {}, fetch: async (u, init) => { seen.push(`${init?.method ?? 'GET'} ${String(u)}`); return json(200, { ok: true }) } })
    await expect(c.api('POST', '/v1/a')).resolves.toEqual({ ok: true })
    await c.text('/v1/b')
    await c.logout()
    expect(seen).toEqual(['POST /v1/a', 'GET /v1/b'])
    expect(global).not.toHaveBeenCalled()
  })
})
