// The demo API as a function: a request goes in, a response comes out. Nothing leaves the browser.
import type { Notification } from '@bank/core'
import { Ctx, HttpError, Reply, matcher, type Route, type State } from './core'
import { accountRoutes } from './routes-account'
import { boletoRoutes } from './routes-boletos'
import { cardRoutes } from './routes-cards'
import { creditRoutes } from './routes-credit'
import { pixRoutes } from './routes-pix'
import { savingsRoutes } from './routes-savings'
import { STATE_KEY, seedState } from './seed'

const routes: Route[] = [...accountRoutes, ...pixRoutes, ...cardRoutes, ...creditRoutes, ...boletoRoutes, ...savingsRoutes]
const find = matcher(routes)

/** Routes that answer without a signed-in customer. */
const open = (path: string) => path.startsWith('/v1/auth/') || path.startsWith('/v1/receipts/')

export interface DemoRequest {
  method: string
  /** Path and query, like '/v1/accounts?x=1'. */
  url: string
  headers?: Record<string, string>
  body?: unknown
}

export interface DemoResponse {
  status: number
  json?: unknown
  text?: string
}

export interface DemoStorage {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

export interface DemoServer {
  handle(req: DemoRequest): DemoResponse
  /** Notifications as they are created (the live stream). */
  subscribe(fn: (n: Notification) => void): () => void
  /** Starts over with fresh data. */
  reset(): void
  state(): State
}

function load(storage: DemoStorage, now: () => number): State {
  try {
    const raw = storage.getItem(STATE_KEY)
    if (raw) {
      const s = JSON.parse(raw) as State
      if (s.v === 1) return s
    }
  } catch {
    /* unreadable: start over */
  }
  return seedState(now())
}

export function createServer(opts: { storage?: DemoStorage; now?: () => number } = {}): DemoServer {
  const now = opts.now ?? Date.now
  const storage = opts.storage
  const listeners = new Set<(n: Notification) => void>()
  let state = storage ? load(storage, now) : seedState(now())
  const persist = (s: State) => {
    try { storage?.setItem(STATE_KEY, JSON.stringify(s)) } catch { /* storage full or off: the demo lives in memory */ }
  }
  persist(state)
  const ctx = new Ctx(state, now, persist, (n) => listeners.forEach((fn) => fn(n)))

  return {
    handle(req) {
      const [path, query = ''] = req.url.split('?')
      const headers: Record<string, string> = {}
      for (const [k, v] of Object.entries(req.headers ?? {})) headers[k.toLowerCase()] = v
      try {
        const hit = find(req.method.toUpperCase(), path)
        if (!hit) throw new HttpError(404, 'NOT_FOUND')
        if (!open(path) && !headers.authorization?.startsWith('Bearer demo-access-')) throw new HttpError(401, 'UNAUTHENTICATED')
        const body = (req.body && typeof req.body === 'object' ? req.body : {}) as Record<string, unknown>
        const out = hit.handler(ctx, { method: req.method, path, query: new URLSearchParams(query), params: hit.params, body, headers }) as unknown
        if (out instanceof Reply) return out.text !== undefined ? { status: out.status, text: out.text } : { status: out.status, json: out.body }
        return { status: 200, json: out }
      } catch (e) {
        if (e instanceof HttpError) return { status: e.status, json: { error: { code: e.code, message: e.message } } }
        return { status: 500, json: { error: { code: 'INTERNAL', message: e instanceof Error ? e.message : 'erro interno' } } }
      }
    },
    subscribe(fn) {
      listeners.add(fn)
      return () => { listeners.delete(fn) }
    },
    reset() {
      state = seedState(now())
      ctx.s = state
      persist(state)
    },
    state: () => ctx.s,
  }
}
