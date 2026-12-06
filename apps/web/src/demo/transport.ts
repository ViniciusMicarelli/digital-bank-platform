// The API client's two transports, answered by the in-browser server instead of the network.
import type { Transport } from '@bank/core'
import type { DemoServer } from './server'

/** A little latency, so loading states show up like they would against a real bank. */
const LATENCY_MS = 60

export function fakeFetch(server: DemoServer, latency = LATENCY_MS): typeof fetch {
  return async (input, init) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.pathname + input.search : input.url
    let body: unknown
    try { body = init?.body ? JSON.parse(String(init.body)) : undefined } catch { body = undefined }
    const headers = (init?.headers ?? {}) as Record<string, string>
    if (latency) await new Promise((r) => setTimeout(r, latency))
    const res = server.handle({ method: init?.method ?? 'GET', url, headers, body })
    if (res.text !== undefined) return new Response(res.text, { status: res.status, headers: { 'Content-Type': 'text/csv; charset=utf-8' } })
    if (res.status === 204) return new Response(null, { status: 204 })
    return new Response(JSON.stringify(res.json ?? {}), { status: res.status, headers: { 'Content-Type': 'application/json' } })
  }
}

/** The notification stream: opens, then sends each notification the server creates. */
export function fakeStream(server: DemoServer): Transport {
  return (_url, _headers, onChunk, signal) =>
    new Promise<void>((resolve) => {
      const off = server.subscribe((n) => onChunk(`id: ${n.id}\nevent: notification\ndata: ${JSON.stringify(n)}\n\n`))
      signal.addEventListener('abort', () => { off(); resolve() }, { once: true })
      onChunk(': demo stream\n\n')
    })
}
