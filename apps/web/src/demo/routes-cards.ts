// Cards: issue, reveal (with step-up), block, controls, monthly limit, wallets, the simulated card network, purchases and disputes.
import type { Card, CardDetails, CardPurchase, CardToken, Dispute, DisputeReason } from '@bank/core'
import {
  Reply, brtMonth, dec, fail, luhn, money, positive, reject, spendingLabelOf, type CardRec, type Ctx, type PurchaseRec, type Route,
} from './core'
import { creditPurchase, creditUsed, refresh as refreshCredit } from './routes-credit'
import { depositToBox } from './routes-savings'

/** Card numbers use BIN 999999, which no issuer uses (same as the real stack's test cards). */
export const newPan = (n: number) => luhn(`999999${String((n * 7919 + 1234567) % 1_000_000_000).padStart(9, '0')}`)

export function issueCard(c: Ctx, kind: Card['kind']): CardRec {
  if (kind === 'TEMPORARY' && c.s.cards.filter((k) => k.kind === 'TEMPORARY' && k.status === 'ACTIVE').length >= 3) fail(422, 'TOO_MANY_TEMPORARY_CARDS')
  const n = ++c.s.seq
  const year = new Date(c.now()).getUTCFullYear() + 5
  const pan = newPan(n)
  const card: CardRec = {
    id: c.uid('card'), kind, status: 'ACTIVE', reason: '', last4: pan.slice(-4), pan, cvv: String(100 + ((n * 37) % 900)),
    month: new Date(c.now()).getUTCMonth() + 1, year, controls: { online: true, international: false, contactless: true }, monthlyLimitCents: null, createdAt: c.iso(),
    ...(kind === 'TEMPORARY' ? { validUntil: c.iso(c.now() + 24 * 3600_000) } : {}),
  }
  c.s.cards.push(card)
  return card
}

const find = (c: Ctx, id: string) => c.s.cards.find((k) => k.id === id) ?? fail(404, 'NOT_FOUND')

const monthUsed = (c: Ctx, card: CardRec) => {
  const month = brtMonth(c.now())
  return c.s.purchases.filter((p) => p.cardId === card.id && (p.status === 'APPROVED' || p.status === 'CLEARED') && brtMonth(Date.parse(p.at)) === month)
    .reduce((a, p) => a + (p.status === 'CLEARED' ? p.clearedCents : p.cents) - p.refundedCents, 0)
}

const cardView = (c: Ctx, k: CardRec): Card => ({
  id: k.id, kind: k.kind, status: k.status, status_reason: k.reason, ...(k.validUntil ? { valid_until: k.validUntil } : {}), last4: k.last4,
  holder_name: c.s.profile.full_name.toUpperCase(), expiry_month: k.month, expiry_year: k.year, controls: k.controls,
  ...(k.monthlyLimitCents ? { monthly_limit: { amount: money(k.monthlyLimitCents), used: money(Math.max(0, monthUsed(c, k))) } } : {}),
})

const purchaseView = (p: PurchaseRec): CardPurchase => ({
  id: p.id, status: p.status, response_code: p.code, reason: p.reason, amount: money(p.cents), cleared_amount: money(p.clearedCents), refunded_amount: money(p.refundedCents),
  merchant_name: p.merchant, function: p.fn, ...(p.installments > 1 ? { installments: p.installments } : {}), created_at: p.at, ...(p.dispute ? { dispute: p.dispute } : {}),
})

/** Sensitive actions carry the token the password confirmation returned. */
const needStepUp = (r: { headers: Record<string, string> }) => {
  if (!r.headers['x-step-up-token']?.startsWith('demo-stepup-')) fail(403, 'STEP_UP_REQUIRED')
}

export interface Authorization { status: 'APPROVED' | 'DECLINED'; code: string; reason: string; purchase: PurchaseRec }

export function authorize(c: Ctx, o: { pan: string; month: number; year: number; cvv: string; cents: number; merchant: string; mcc: string; country: string; channel: string; fn: 'DEBIT' | 'CREDIT'; installments: number }): Authorization {
  const card = c.s.cards.find((k) => k.pan === o.pan)
  const base: PurchaseRec = {
    id: c.uid('auth'), cardId: card?.id ?? '', status: 'DECLINED', code: '', reason: '', cents: o.cents, clearedCents: 0, refundedCents: 0, merchant: o.merchant, fn: o.fn,
    installments: o.fn === 'CREDIT' ? o.installments : 1, at: c.iso(), category: spendingLabelOf(o.mcc),
  }
  const decline = (code: string, reason: string): Authorization => {
    base.code = code
    base.reason = reason
    c.s.purchases.push(base)
    return { status: 'DECLINED', code, reason, purchase: base }
  }
  if (!card) return decline('14', 'unknown card')
  if (card.status === 'CANCELLED') return decline('46', card.reason === 'USED' ? 'temporary card already used' : 'card cancelled')
  if (card.status === 'BLOCKED') return decline('62', 'card blocked')
  if (card.validUntil && Date.parse(card.validUntil) <= c.now()) return decline('54', 'temporary card expired')
  if (card.month !== o.month || card.year !== o.year) return decline('54', 'expiry date does not match')
  if (card.cvv !== o.cvv) return decline('82', 'wrong CVV')
  if (o.country !== 'BR' && !card.controls.international) return decline('57', 'international purchases disabled')
  if (o.channel === 'ONLINE' && !card.controls.online) return decline('57', 'online purchases disabled')
  if (o.channel === 'CONTACTLESS' && !card.controls.contactless) return decline('57', 'contactless disabled')
  if (card.monthlyLimitCents && monthUsed(c, card) + o.cents > card.monthlyLimitCents) return decline('61', 'card monthly limit')
  if (o.fn === 'DEBIT') {
    if (o.cents > c.availableCents()) return decline('51', 'INSUFFICIENT_FUNDS')
  } else {
    refreshCredit(c)
    if (!c.s.credit) return decline('57', 'NO_CREDIT_LINE')
    if (c.s.credit.limitCents - creditUsed(c) < o.cents) return decline('51', 'INSUFFICIENT_LIMIT')
  }
  base.status = 'APPROVED'
  base.code = '00'
  base.cardId = card.id
  c.s.purchases.push(base)
  if (card.kind === 'TEMPORARY') {
    card.status = 'CANCELLED'
    card.reason = 'USED'
  }
  return { status: 'APPROVED', code: '00', reason: '', purchase: base }
}

/** The store confirms the purchase: debit leaves the account (and rounds up), credit lands on the invoice. */
export function clear(c: Ctx, p: PurchaseRec) {
  if (p.status === 'CLEARED') return
  if (p.status !== 'APPROVED') fail(422, 'NOT_CLEARED')
  if (p.fn === 'CREDIT') {
    const result = creditPurchase(c, { cents: p.cents, merchant: p.merchant, installments: p.installments })
    if (!result.ok) {
      p.status = 'DECLINED'
      p.code = result.code
      p.reason = result.reason
      return
    }
  } else {
    c.post({ type: 'DEBIT_CARD_PURCHASE', direction: 'DEBIT', cents: p.cents, counterparty: p.merchant, description: 'Compra no débito' })
  }
  p.status = 'CLEARED'
  p.clearedCents = p.cents
  c.spent(p.cents, p.category, p.merchant)
  c.notify('CARD', 'Compra aprovada', `${dec(p.cents).replace('.', ',')} reais em ${p.merchant}${p.fn === 'CREDIT' ? ' (crédito)' : ''}.`)
  if (p.fn === 'DEBIT') {
    const diff = (100 - (p.cents % 100)) % 100
    for (const box of c.s.boxes) {
      if (box.status !== 'ACTIVE' || !box.roundUp || diff === 0 || diff > c.availableCents()) continue
      depositToBox(c, box, diff, 'ROUND_UP')
    }
  }
}

export function refundPurchase(c: Ctx, p: PurchaseRec, cents: number) {
  if (p.status !== 'CLEARED') fail(422, 'NOT_CLEARED')
  if (cents > p.clearedCents - p.refundedCents) fail(422, 'NOTHING_TO_DISPUTE')
  p.refundedCents += cents
  c.spent(-cents, p.category, p.merchant)
  if (p.fn === 'DEBIT') c.post({ type: 'CARD_REFUND', direction: 'CREDIT', cents, counterparty: p.merchant, description: 'Estorno de compra' })
  else {
    const open = c.s.invoices.find((i) => i.status === 'OPEN')
    open?.items.push({ kind: 'REFUND', cents, description: `Estorno ${p.merchant}`, at: c.iso() })
  }
  c.notify('CARD', 'Estorno recebido', `${dec(cents).replace('.', ',')} reais de ${p.merchant} voltaram.`)
}

export function openDispute(c: Ctx, card: CardRec, p: PurchaseRec, o: { reason: DisputeReason; cents?: number; description: string }): Dispute {
  if (p.status !== 'CLEARED') fail(422, 'NOT_CLEARED')
  if (c.now() - Date.parse(p.at) > 90 * 86_400_000) fail(422, 'DISPUTE_WINDOW_CLOSED')
  if (p.dispute) fail(409, 'DISPUTE_ALREADY_OPEN')
  const left = p.clearedCents - p.refundedCents
  if (left <= 0) fail(422, 'NOTHING_TO_DISPUTE')
  const amount = o.reason === 'NOT_RECOGNIZED' || !o.cents ? left : Math.min(o.cents, left)
  const d: Dispute = {
    id: c.uid('dsp'), authorization_id: p.id, card_id: card.id, account_id: c.s.account.id, reason: o.reason, amount: money(amount), description: o.description,
    status: 'OPEN', decided_by: '', decision_reason: '', created_at: c.iso(), merchant_name: p.merchant, purchased_at: p.at,
  }
  p.dispute = d
  if (o.reason === 'NOT_RECOGNIZED') {
    card.status = 'BLOCKED'
    card.reason = 'FRAUD_SUSPECTED'
  }
  c.notify('CARD', 'Contestação aberta', `Vamos analisar a compra em ${p.merchant}.`)
  return d
}

export const cardRoutes: Route[] = [
  ['GET', '/v1/accounts/:id/cards', (c) => ({ cards: c.s.cards.map((k) => cardView(c, k)) })],
  ['POST', '/v1/accounts/:id/cards', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const kind = r.body.kind as Card['kind']
    if (!['VIRTUAL', 'PHYSICAL', 'TEMPORARY'].includes(kind)) reject('Tipo de cartão inválido.')
    const card = issueCard(c, kind)
    c.notify('CARD', 'Cartão criado', kind === 'PHYSICAL' ? 'Seu cartão físico foi pedido (na demonstração, ele já funciona).' : 'Seu cartão está pronto para usar.')
    c.save()
    return cardView(c, card)
  })],
  ['POST', '/v1/accounts/:id/cards/:cid/reveal', (c, r) => {
    needStepUp(r)
    const k = find(c, r.params.cid)
    if (k.status !== 'ACTIVE') fail(422, 'CARD_COMPROMISED')
    const d: CardDetails = { pan: k.pan, expiry_month: k.month, expiry_year: k.year, cvv: k.cvv }
    return d
  }],
  ['POST', '/v1/accounts/:id/cards/:cid/block', (c, r) => {
    const k = find(c, r.params.cid)
    if (k.status === 'ACTIVE') { k.status = 'BLOCKED'; k.reason = 'CUSTOMER' }
    c.save()
    return new Reply(204)
  }],
  ['POST', '/v1/accounts/:id/cards/:cid/unblock', (c, r) => {
    const k = find(c, r.params.cid)
    if (k.reason === 'FRAUD_SUSPECTED') fail(422, 'CARD_COMPROMISED')
    if (k.status === 'BLOCKED') { k.status = 'ACTIVE'; k.reason = '' }
    c.save()
    return new Reply(204)
  }],
  ['PUT', '/v1/accounts/:id/cards/:cid/controls', (c, r) => {
    const k = find(c, r.params.cid)
    k.controls = { online: !!r.body.online, international: !!r.body.international, contactless: !!r.body.contactless }
    c.save()
    return new Reply(204)
  }],
  ['PATCH', '/v1/cards/:cid/controls', (c, r) => {
    const k = find(c, r.params.cid)
    if (typeof r.body.frozen === 'boolean' && k.reason !== 'FRAUD_SUSPECTED' && k.status !== 'CANCELLED') {
      k.status = r.body.frozen ? 'BLOCKED' : 'ACTIVE'
      k.reason = r.body.frozen ? 'CUSTOMER' : ''
    }
    if (typeof r.body.allow_online === 'boolean') k.controls.online = r.body.allow_online
    if (typeof r.body.allow_international === 'boolean') k.controls.international = r.body.allow_international
    if (typeof r.body.allow_contactless === 'boolean') k.controls.contactless = r.body.allow_contactless
    if ('monthly_spend_limit_cents' in r.body && r.body.monthly_spend_limit_cents !== null && r.body.monthly_spend_limit_cents !== undefined) {
      const cents = r.body.monthly_spend_limit_cents
      if (cents === 0) {
        k.monthlyLimitCents = null
      } else {
        if (typeof cents !== 'number' || !Number.isInteger(cents) || cents < 0) reject('Limite mensal inválido.')
        if (cents < monthUsed(c, k)) fail(422, 'LIMIT_BELOW_USED')
        k.monthlyLimitCents = cents
      }
    }
    c.save()
    return {
      frozen: k.status === 'BLOCKED',
      allow_online: k.controls.online,
      allow_international: k.controls.international,
      allow_contactless: k.controls.contactless,
      monthly_spend_limit_cents: k.monthlyLimitCents ?? 0,
    }
  }],
  ['PUT', '/v1/accounts/:id/cards/:cid/monthly-limit', (c, r) => {
    const k = find(c, r.params.cid)
    const amount = positive(r.body.amount)
    if (amount < monthUsed(c, k)) fail(422, 'LIMIT_BELOW_USED')
    k.monthlyLimitCents = amount
    c.save()
    return new Reply(204)
  }],
  ['DELETE', '/v1/accounts/:id/cards/:cid/monthly-limit', (c, r) => {
    find(c, r.params.cid).monthlyLimitCents = null
    c.save()
    return new Reply(204)
  }],
  ['GET', '/v1/accounts/:id/cards/:cid/purchases', (c, r) => ({
    purchases: c.s.purchases.filter((p) => p.cardId === r.params.cid).sort((a, b) => (a.at < b.at ? 1 : -1)).map(purchaseView),
  })],
  ['POST', '/v1/accounts/:id/cards/:cid/purchases/:pid/disputes', (c, r) => {
    const card = find(c, r.params.cid)
    const p = c.s.purchases.find((x) => x.id === r.params.pid && x.cardId === card.id) ?? fail(404, 'NOT_FOUND')
    const reason = r.body.reason as DisputeReason
    if (!['NOT_RECOGNIZED', 'NOT_RECEIVED', 'DUPLICATE', 'WRONG_AMOUNT', 'CANCELLED'].includes(reason)) reject('Escolha o motivo da contestação.')
    const d = openDispute(c, card, p, { reason, cents: r.body.amount ? positive(r.body.amount) : undefined, description: String(r.body.description ?? '').slice(0, 500) })
    c.save()
    return d
  }],

  // ---- wallets (Apple Pay and friends)
  ['GET', '/v1/accounts/:id/cards/:cid/tokens', (c, r) => ({ tokens: (c.s.tokens[r.params.cid] ?? []).filter((t) => t.status !== 'DELETED').map(({ cardId: _c, ...t }) => t) })],
  ['POST', '/v1/accounts/:id/cards/:cid/tokens', (c, r) => {
    needStepUp(r)
    const k = find(c, r.params.cid)
    if (k.kind === 'TEMPORARY') fail(422, 'TEMPORARY_CARD')
    const wallet = String(r.body.wallet ?? '')
    if (!['APPLE_PAY', 'GOOGLE_PAY', 'SAMSUNG_PAY', 'MERCHANT'].includes(wallet)) reject('Carteira inválida.')
    const n = c.s.seq + 1
    const token: CardToken & { cardId: string } = {
      id: c.uid('tok'), cardId: k.id, wallet, device_name: String(r.body.device_name ?? '').slice(0, 40), status: 'ACTIVE', last4: String(1000 + ((n * 53) % 9000)),
      token_pan: luhn(`999998${String((n * 104729) % 1_000_000_000).padStart(9, '0')}`),
    }
    ;(c.s.tokens[k.id] ??= []).push(token)
    c.save()
    const { cardId: _c, ...view } = token
    return view
  }],
  ['POST', '/v1/accounts/:id/cards/:cid/tokens/:tid/suspend', (c, r) => { setToken(c, r.params.cid, r.params.tid, 'SUSPENDED'); return new Reply(204) }],
  ['POST', '/v1/accounts/:id/cards/:cid/tokens/:tid/resume', (c, r) => { needStepUp(r); setToken(c, r.params.cid, r.params.tid, 'ACTIVE'); return new Reply(204) }],
  ['DELETE', '/v1/accounts/:id/cards/:cid/tokens/:tid', (c, r) => { setToken(c, r.params.cid, r.params.tid, 'DELETED'); return new Reply(204) }],

  // ---- the simulated card network
  ['POST', '/v1/sandbox/card-network/authorizations', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const b = r.body
    const a = authorize(c, {
      pan: String(b.pan ?? ''), month: Number(b.expiry_month), year: Number(b.expiry_year), cvv: String(b.cvv ?? ''), cents: positive(b.amount),
      merchant: String(b.merchant_name ?? 'LOJA').slice(0, 40), mcc: String(b.mcc ?? ''), country: String(b.country ?? 'BR'), channel: String(b.channel ?? 'ONLINE'),
      fn: b.function === 'CREDIT' ? 'CREDIT' : 'DEBIT', installments: Math.max(1, Math.min(12, Number(b.installments) || 1)),
    })
    c.save()
    return { id: a.purchase.id, status: a.status, response_code: a.code, reason: a.reason }
  })],
  ['POST', '/v1/sandbox/card-network/authorizations/:aid/clear', (c, r) => {
    const p = c.s.purchases.find((x) => x.id === r.params.aid) ?? fail(404, 'NOT_FOUND')
    clear(c, p)
    c.save()
    return new Reply(204)
  }],
  ['POST', '/v1/sandbox/card-network/authorizations/:aid/refund', (c, r) => {
    const p = c.s.purchases.find((x) => x.id === r.params.aid) ?? fail(404, 'NOT_FOUND')
    refundPurchase(c, p, positive(r.body.amount))
    c.save()
    return new Reply(204)
  }],
]

function setToken(c: Ctx, cardId: string, tokenId: string, status: CardToken['status']) {
  const t = (c.s.tokens[cardId] ?? []).find((x) => x.id === tokenId) ?? fail(404, 'NOT_FOUND')
  t.status = status
  c.save()
}
