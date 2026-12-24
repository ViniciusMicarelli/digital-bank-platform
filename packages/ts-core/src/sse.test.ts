import { describe, expect, it, vi } from 'vitest'
import { createClient } from './client'
import { openStream, SSEParser, StreamError, type Transport } from './sse'

describe('SSEParser', () => {
  it('parses events split across chunks, skipping pings', () => {
    const p = new SSEParser()
    expect(p.push('retry: 2000\n\n: ping\n\nid: 1\nevent: notif')).toEqual([])
    expect(p.push('ication\ndata: {"a":1}\n\n')).toEqual([{ id: '1', event: 'notification', data: '{"a":1}' }])
  })
  it('joins multi-line data and handles CRLF', () => {
    const p = new SSEParser()
    expect(p.push('data: one\r\ndata: two\r\n\r\n')).toEqual([{ id: undefined, event: 'message', data: 'one\ntwo' }])
  })
})

describe('openStream and 401', () => {
  const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

  it('the first 401 asks for a fresh token, the repeated one reports it and stops the stream', async () => {
    const calls: boolean[] = []
    const tokens = vi.fn(async () => 'tok')
    const transport: Transport = vi.fn(async () => { throw new StreamError(401) })
    openStream({ url: '/s', token: tokens, transport, retryMs: 1, onEvent: () => {}, onUnauthorized: (r) => calls.push(r) })
    await sleep(40)
    expect(calls).toEqual([false, true])
    expect(transport).toHaveBeenCalledTimes(2) // no third try
  })

  it('other failures never report 401 and keep retrying', async () => {
    const onUnauthorized = vi.fn()
    const transport: Transport = vi.fn(async () => { throw new StreamError(503) })
    const stop = openStream({ url: '/s', token: async () => 't', transport, retryMs: 1, onEvent: () => {}, onUnauthorized })
    await sleep(30)
    stop()
    expect(onUnauthorized).not.toHaveBeenCalled()
    expect(vi.mocked(transport).mock.calls.length).toBeGreaterThan(2)
  })

  it('a connection that delivered data resets the count: one 401 later is a first 401 again', async () => {
    const calls: boolean[] = []
    let n = 0
    const transport: Transport = async (_u, _h, onChunk) => {
      n++
      if (n === 1) throw new StreamError(401)
      if (n === 2) { onChunk(': ping\n\n'); throw new StreamError(503) }
      if (n === 3) throw new StreamError(401)
      await sleep(50)
    }
    const stop = openStream({ url: '/s', token: async () => 't', transport, retryMs: 1, onEvent: () => {}, onUnauthorized: (r) => calls.push(r) })
    await sleep(40)
    stop()
    expect(calls).toEqual([false, false])
  })

  it('wired to the client: a repeated 401 with a fresh token ends the session; a single one only refreshes', async () => {
    const saved: (string | null)[] = []
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ access_token: 'a2', refresh_token: 'r2' }), { status: 200 }))
    const client = createClient({ baseURL: '', fetch: fetchMock as unknown as typeof fetch, save: async (t) => { saved.push(t) } })
    client.restore('r1')
    const states: boolean[] = []
    client.onSessionChange((v) => states.push(v))
    const transport: Transport = vi.fn(async () => { throw new StreamError(401) })
    openStream({
      url: '/s', token: client.ensureAccess, transport, retryMs: 1, onEvent: () => {},
      onUnauthorized: (repeated) => (repeated ? client.endSession() : client.rejectAccess()),
    })
    await sleep(50)
    expect(states.at(-1)).toBe(false)
    expect(saved.at(-1)).toBeNull()
    expect(client.hasSession()).toBe(false)
    expect(fetchMock.mock.calls.length).toBe(2) // refresh before each attempt (rejectAccess dropped the first token)
  })
})
