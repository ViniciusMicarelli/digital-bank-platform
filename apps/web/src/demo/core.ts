// The demo bank: an in-memory copy of the API's contracts (packages/ts-core/src/types.ts) that runs in
// the browser. Nothing here touches the network. State lives in sessionStorage so a refresh keeps the
// session; "Reiniciar demo" starts over.
import type { Card, CardPurchase, CardToken, Dispute, LimitRequest, Money, Notification, PixKey, SpendingCategory } from '@bank/core'

export const DEMO_EMAIL = 'ana@example.com'
export const DEMO_PASSWORD = 'demo1234'
export const DEMO_CODE = '123456'

export class HttpError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message?: string) {
    super(message ?? code)
    this.status = status
    this.code = code
  }
}

/** A business error: the code is one the app already knows how to word (errors.ts). */
export const fail = (status: number, code: string, message?: string): never => {
  throw new HttpError(status, code, message)
}
/** An error with its own wording (shown as is: 400 with a message). */
export const reject = (message: string): never => fail(400, 'INVALID_REQUEST', message)

export interface Tx {
  id: string
  type: string
  direction: 'DEBIT' | 'CREDIT'
  cents: number
  counterparty: string
  description: string
  at: string
  e2e?: string
  cpBranch: string
  cpNumber: string
}

/** What a customer spent (negative: money back), for the spending summary and the budgets. */
export interface Spend {
  at: string
  cents: number
  category: SpendingCategory
  merchant: string
}

export interface PixTransferRec {
  id: string
  direction: 'incoming' | 'outgoing'
  status: string
  key: string
  name: string
  document: string
  bank: string
  cents: number
  description: string
  at: string
  refundedCents: number
}

export interface Contact {
  key: string
  name: string
  bank: string
  nickname: string
  favorite: boolean
  lastAt?: string
  times: number
}

export interface QrRec {
  txid: string
  key: string
  cents: number | null
  description: string
  oneTime: boolean
  expiresAt: number | null
  used: boolean
}

export interface CardRec {
  id: string
  kind: Card['kind']
  status: Card['status']
  reason: string
  validUntil?: string
  last4: string
  pan: string
  cvv: string
  month: number
  year: number
  controls: Card['controls']
  monthlyLimitCents: number | null
  createdAt: string
}

export interface PurchaseRec {
  id: string
  cardId: string
  status: CardPurchase['status']
  code: string
  reason: string
  cents: number
  clearedCents: number
  refundedCents: number
  merchant: string
  fn: 'DEBIT' | 'CREDIT'
  installments: number
  at: string
  dispute?: Dispute
  category: SpendingCategory
}

export interface InvoiceItem {
  kind: string
  cents: number
  description: string
  at: string
}

export interface InvoiceRec {
  id: string
  status: 'OPEN' | 'CLOSED' | 'PAID' | 'OVERDUE'
  closing: string
  due: string
  items: InvoiceItem[]
}

export interface PlanRec {
  id: string
  description: string
  totalCents: number
  installments: number
  billed: number
  installmentCents: number
  at: string
}

export interface CreditRec {
  id: string
  limitCents: number
  closingDay: number
  rate: number
}

export interface BoletoRec {
  line: string
  payee: string
  document: string
  bank: string
  due: string
  cents: number
  behavior: '' | 'PAID' | 'REJECT'
}

export interface BoletoPaymentRec {
  id: string
  line: string
  status: string
  failure: string
  payee: string
  bank: string
  due: string
  cents: number
  scheduledFor: string
  at: string
}

export interface BoxRec {
  id: string
  name: string
  goalCents: number | null
  status: 'ACTIVE' | 'CLOSED'
  at: string
  rateBp: number
  roundUp: boolean
  schedule: { cents: number; day: number; nextRun: string; lastFailure: string } | null
  movements: { id: string; kind: 'DEPOSIT' | 'WITHDRAWAL' | 'YIELD'; source: '' | 'ROUND_UP' | 'SCHEDULE'; cents: number; at: string }[]
}

export interface State {
  v: 1
  seq: number
  customerId: string
  email: string
  profile: { full_name: string; cpf: string; birth_date: string; phone: string; address: Record<string, string> }
  account: { id: string; number: string; branch: string; openedAt: string }
  limits: { per_transaction: number; daily: number; nightly: number }
  ledger: Tx[]
  spend: Spend[]
  keys: (PixKey & { cents?: never })[]
  contacts: Contact[]
  transfers: PixTransferRec[]
  /** Pix contestations (simulated MED); absent in states saved before they existed. */
  contestations?: { id: string; transferId: string; reason: string; description: string; cents: number; at: string }[]
  qrs: QrRec[]
  cards: CardRec[]
  purchases: PurchaseRec[]
  tokens: Record<string, (CardToken & { cardId: string })[]>
  credit: CreditRec | null
  invoices: InvoiceRec[]
  plans: PlanRec[]
  limitRequests: LimitRequest[]
  boletos: BoletoRec[]
  boletoPayments: BoletoPaymentRec[]
  boxes: BoxRec[]
  budgets: { category: string; cents: number }[]
  notifications: Notification[]
  prefs: { push: boolean; email: boolean }
  sessions: { id: string; device: string; ip: string; created_at: string; last_used_at: string }[]
  totp: boolean
  idempotency: Record<string, unknown>
  /** Body fingerprint per Idempotency-Key, for the endpoints that answer 409 on a different body. */
  idempotencyFp?: Record<string, string>
}

export interface Req {
  method: string
  path: string
  query: URLSearchParams
  params: Record<string, string>
  body: Record<string, any>
  headers: Record<string, string>
}

/** A reply other than 200 with the returned value as JSON. */
export class Reply {
  status: number
  body: unknown
  text?: string
  constructor(status: number, body?: unknown, text?: string) {
    this.status = status
    this.body = body
    this.text = text
  }
}

export type Handler = (c: Ctx, r: Req) => unknown | Promise<unknown>
export type Route = [method: string, pattern: string, handler: Handler]

export const cents = (amount: unknown): number => {
  const s = String(amount ?? '')
  if (!/^\d+(\.\d{1,2})?$/.test(s)) return fail(400, 'INVALID_AMOUNT')
  const [u, c = ''] = s.split('.')
  return Number(u) * 100 + Number(c.padEnd(2, '0'))
}
export const dec = (c: number) => `${c < 0 ? '-' : ''}${Math.floor(Math.abs(c) / 100)}.${String(Math.abs(c) % 100).padStart(2, '0')}`
export const money = (c: number): Money => ({ amount: dec(c), currency: 'BRL' })
export const positive = (amount: unknown) => {
  const c = cents(amount)
  if (c <= 0) fail(400, 'INVALID_AMOUNT')
  return c
}

/** Brasília date (YYYY-MM-DD) of an instant. */
export const brtDay = (ms: number) => new Date(ms - 3 * 3600_000).toISOString().slice(0, 10)
export const brtMonth = (ms: number) => brtDay(ms).slice(0, 7)
export const brtHour = (ms: number) => new Date(ms - 3 * 3600_000).getUTCHours()
export const dayMs = (day: string) => Date.parse(`${day}T03:00:00Z`)
export const addDays = (day: string, n: number) => new Date(Date.parse(`${day}T12:00:00Z`) + n * 86_400_000).toISOString().slice(0, 10)
export function addMonths(day: string, n: number, clampDay?: number): string {
  const [y, m, d] = day.split('-').map(Number)
  const t = new Date(Date.UTC(y, m - 1 + n, 1))
  const last = new Date(Date.UTC(t.getUTCFullYear(), t.getUTCMonth() + 1, 0)).getUTCDate()
  const dd = Math.min(clampDay ?? d, last)
  return `${t.getUTCFullYear()}-${String(t.getUTCMonth() + 1).padStart(2, '0')}-${String(dd).padStart(2, '0')}`
}

/** A short authentication code for a receipt (not a security feature: the demo has no secrets). */
export function authCode(id: string): string {
  let h = 2166136261
  let out = ''
  for (let round = 0; round < 4; round++) {
    for (const ch of `${id}:${round}`) h = Math.imul(h ^ ch.charCodeAt(0), 16777619) >>> 0
    out += h.toString(16).padStart(8, '0')
  }
  return out.toUpperCase()
}

export function luhn(partial: string): string {
  let sum = 0
  for (let i = 0; i < partial.length; i++) {
    let d = Number(partial[partial.length - 1 - i])
    if (i % 2 === 0) {
      d *= 2
      if (d > 9) d -= 9
    }
    sum += d
  }
  return partial + String((10 - (sum % 10)) % 10)
}

export const spendingLabelOf = (mcc: string): SpendingCategory => {
  const m = Number(mcc)
  if ([5411, 5412, 5441, 5462, 5812, 5814].includes(m)) return 'FOOD'
  if ([4111, 4121, 5541, 5542, 4112].includes(m)) return 'TRANSPORT'
  if ([5912, 8011, 8021, 8062].includes(m)) return 'HEALTH'
  if ([4899, 5815, 5816, 5817, 7372].includes(m)) return 'SUBSCRIPTIONS'
  if ([7832, 7941, 7996, 5945].includes(m)) return 'LEISURE'
  if ([4511, 7011, 4722].includes(m)) return 'TRAVEL'
  if ([5200, 5712, 5719].includes(m)) return 'HOME'
  if ([8220, 8299, 8211].includes(m)) return 'EDUCATION'
  if ([5651, 5661, 5732, 5999, 5311, 5691].includes(m)) return 'SHOPPING'
  return 'OTHER'
}

/** Everything a handler needs: the state, the clock, and the few operations that touch several features. */
export class Ctx {
  s: State
  clock: () => number
  private persist: (s: State) => void
  private emit: (n: Notification) => void
  suppress = false

  constructor(s: State, clock: () => number, persist: (s: State) => void, emit: (n: Notification) => void) {
    this.s = s
    this.clock = clock
    this.persist = persist
    this.emit = emit
  }

  now() { return this.clock() }
  iso(ms = this.now()) { return new Date(ms).toISOString() }
  today() { return brtDay(this.now()) }
  uid(prefix: string) { return `${prefix}_${String(++this.s.seq).padStart(6, '0')}` }
  save() { if (!this.suppress) this.persist(this.s) }

  postedCents() { return this.s.ledger.reduce((a, t) => a + (t.direction === 'CREDIT' ? t.cents : -t.cents), 0) }
  /** Approved card purchases not yet cleared: held, not yet in the statement. */
  pendingCents() { return this.s.purchases.filter((p) => p.status === 'APPROVED' && p.fn === 'DEBIT').reduce((a, p) => a + p.cents, 0) }
  availableCents() { return this.postedCents() - this.pendingCents() }

  post(t: Omit<Tx, 'id' | 'at' | 'cpBranch' | 'cpNumber'> & { at?: string; cpBranch?: string; cpNumber?: string }): Tx {
    const tx: Tx = { cpBranch: '0001', cpNumber: '', ...t, id: this.uid('stm'), at: t.at ?? this.iso() }
    this.s.ledger.push(tx)
    return tx
  }

  spent(cents: number, category: SpendingCategory, merchant: string, at = this.iso()) {
    this.s.spend.push({ at, cents, category, merchant })
  }

  notify(category: string, title: string, body: string) {
    const n: Notification = { id: this.uid('ntf'), category, title, body, occurred_at: this.iso(), read: false }
    this.s.notifications.unshift(n)
    if (this.s.notifications.length > 200) this.s.notifications.length = 200
    if (!this.suppress) this.emit(n)
    return n
  }

  /** The same answer for the same Idempotency-Key, like the real API. */
  once<T>(key: string | undefined, run: () => T, fingerprint?: string): T {
    if (!key) return run()
    if (fingerprint !== undefined) {
      const used = this.s.idempotencyFp?.[key]
      if (used !== undefined && used !== fingerprint) fail(409, 'IDEMPOTENCY_CONFLICT')
    }
    const seen = this.s.idempotency[key] as { __reply?: { status: number; body: unknown; text?: string } } | undefined
    if (seen !== undefined) return (seen.__reply ? new Reply(seen.__reply.status, seen.__reply.body, seen.__reply.text) : seen) as T
    const result = run()
    if (fingerprint !== undefined) {
      const fps = (this.s.idempotencyFp ??= {})
      fps[key] = fingerprint
      const fpKeys = Object.keys(fps)
      if (fpKeys.length > 300) delete fps[fpKeys[0]]
    }
    this.s.idempotency[key] = result instanceof Reply ? { __reply: { status: result.status, body: result.body, text: result.text } } : result
    const keys = Object.keys(this.s.idempotency)
    if (keys.length > 300) delete this.s.idempotency[keys[0]]
    return result
  }

  /** Money out of the checking account: refuses when it is not there or the limits say no. */
  assertCanSpend(c: number, opts: { limits?: boolean } = {}) {
    if (c > this.availableCents()) fail(422, 'INSUFFICIENT_FUNDS')
    if (opts.limits) {
      const { per_transaction, daily, nightly } = this.s.limits
      if (c > per_transaction) fail(422, 'LIMIT_EXCEEDED')
      const used = this.usedLimits()
      if (used.daily + c > daily) fail(422, 'LIMIT_EXCEEDED')
      const hour = brtHour(this.now())
      if ((hour >= 20 || hour < 6) && used.nightly + c > nightly) fail(422, 'LIMIT_EXCEEDED')
    }
  }

  usedLimits() {
    const today = this.today()
    let daily = 0
    let nightly = 0
    for (const t of this.s.ledger) {
      if (t.direction !== 'DEBIT' || !['PIX_OUT', 'BOLETO_PAYMENT', 'INTERNAL_TRANSFER'].includes(t.type)) continue
      if (brtDay(Date.parse(t.at)) !== today) continue
      daily += t.cents
      const h = brtHour(Date.parse(t.at))
      if (h >= 20 || h < 6) nightly += t.cents
    }
    return { daily, nightly }
  }
}

// ---------------------------------------------------------------- routing

const compile = (pattern: string) => {
  const names: string[] = []
  const re = new RegExp('^' + pattern.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/:(\w+)/g, (_, n: string) => { names.push(n); return '([^/]+)' }) + '/?$')
  return { re, names }
}

export function matcher(routes: Route[]) {
  const table = routes.map(([method, pattern, handler]) => ({ method, ...compile(pattern), handler }))
  return (method: string, path: string) => {
    for (const r of table) {
      if (r.method !== method) continue
      const m = r.re.exec(path)
      if (!m) continue
      const params: Record<string, string> = {}
      r.names.forEach((n, i) => { params[n] = decodeURIComponent(m[i + 1]) })
      return { handler: r.handler, params }
    }
    return null
  }
}

export const pathOnly = (url: string) => url.split('?')[0]
