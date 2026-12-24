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

  describe('401 clears the session', () => {
    const unauthorized = () => json(401, { error: { code: 'UNAUTHENTICATED' } })

    it('when the retry after a refresh is still 401', async () => {
      const saved: (string | null)[] = []
      const states: boolean[] = []
      const c = createClient({ baseURL: '', save: (t) => { saved.push(t) } })
      c.onSessionChange((s) => states.push(s))
      c.restore('r1')
      vi.stubGlobal('fetch', vi.fn(async (u: string) => (u.endsWith('/v1/auth/refresh') ? json(200, { access_token: 'a2', refresh_token: 'r2' }) : unauthorized())))
      await expect(c.api('GET', '/v1/accounts')).rejects.toMatchObject({ status: 401 })
      expect(c.hasSession()).toBe(false)
      expect(saved.at(-1)).toBeNull()
      expect(states.at(-1)).toBe(false)
    })

    it('when the refresh token itself is rejected', async () => {
      const saved: (string | null)[] = []
      const c = createClient({ baseURL: '', save: (t) => { saved.push(t) } })
      c.restore('r1')
      vi.stubGlobal('fetch', vi.fn(async (u: string) => (u.endsWith('/v1/auth/refresh') ? json(401, {}) : unauthorized())))
      await expect(c.api('GET', '/v1/accounts')).rejects.toBeInstanceOf(ApiError)
      expect(c.hasSession()).toBe(false)
      expect(saved).toEqual([null])
    })

    it('also for text responses such as a CSV export', async () => {
      const c = createClient({ baseURL: '', save: () => {} })
      c.restore('r1')
      vi.stubGlobal('fetch', vi.fn(async (u: string) => (u.endsWith('/v1/auth/refresh') ? json(200, { access_token: 'a2', refresh_token: 'r2' }) : unauthorized())))
      await expect(c.text('/v1/export.csv')).rejects.toMatchObject({ status: 401 })
      expect(c.hasSession()).toBe(false)
    })

    it('not for a wrong password on an auth route (the login screen keeps its session state)', async () => {
      const saved: (string | null)[] = []
      const c = createClient({ baseURL: '', save: (t) => { saved.push(t) } })
      c.restore('r1')
      vi.stubGlobal('fetch', vi.fn(async (u: string) => (u.endsWith('/v1/auth/refresh') ? json(200, { access_token: 'a2', refresh_token: 'r2' }) : unauthorized())))
      await expect(c.stepUp('wrong')).rejects.toMatchObject({ status: 401 })
      expect(saved).toEqual(['r2'])
      expect(c.hasSession()).toBe(true)
    })

    it('not when the gateway is down during the refresh (a 5xx is not a rejection)', async () => {
      const c = createClient({ baseURL: '', save: () => {} })
      c.restore('r1')
      vi.stubGlobal('fetch', vi.fn(async (u: string) => (u.endsWith('/v1/auth/refresh') ? json(503, {}) : unauthorized())))
      await expect(c.api('GET', '/v1/accounts')).rejects.toMatchObject({ status: 401 })
      expect(c.hasSession()).toBe(true)
    })

    it('a signed-out client that gets a 401 has nothing to clear and saves nothing', async () => {
      const saved: (string | null)[] = []
      const c = createClient({ baseURL: '', save: (t) => { saved.push(t) } })
      vi.stubGlobal('fetch', vi.fn(async () => unauthorized()))
      await expect(c.api('GET', '/v1/accounts')).rejects.toMatchObject({ status: 401 })
      expect(saved).toEqual([])
    })
  })

  it('a retry after a refresh sends the same Idempotency-Key and the new token', async () => {
    const c = createClient({ baseURL: '', save: () => {} })
    c.restore('r1')
    const seen: { key?: string; auth?: string }[] = []
    vi.stubGlobal('fetch', vi.fn(async (u: string, init: RequestInit) => {
      if (u.endsWith('/v1/auth/refresh')) return json(200, { access_token: 'a2', refresh_token: 'r2' })
      const h = init.headers as Record<string, string>
      seen.push({ key: h['Idempotency-Key'], auth: h.Authorization })
      return seen.length === 1 ? json(401, {}) : json(200, { ok: true })
    }))
    await c.api('POST', '/v1/pix', { idempotent: 'k-1' })
    expect(seen.map((s) => s.key)).toEqual(['k-1', 'k-1'])
    expect(seen[1].auth).toBe('Bearer a2')
  })

  it('a request without a fixed key gets a fresh one (idempotent: true)', async () => {
    const c = createClient({ baseURL: '', save: () => {}, fetch: async (_u, init) => json(200, { key: (init?.headers as Record<string, string>)['Idempotency-Key'] }) })
    const a = await c.api<{ key: string }>('POST', '/x', { idempotent: true })
    const b = await c.api<{ key: string }>('POST', '/x', { idempotent: true })
    expect(a.key).toMatch(/^[0-9a-f-]{36}$/)
    expect(a.key).not.toBe(b.key)
  })

  it('no Idempotency-Key header unless asked', async () => {
    const c = createClient({ baseURL: '', save: () => {}, fetch: async (_u, init) => json(200, { has: 'Idempotency-Key' in (init?.headers as object) }) })
    expect(await c.api('GET', '/x')).toEqual({ has: false })
  })
})
