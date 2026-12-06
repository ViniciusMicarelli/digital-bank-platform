// The credit line: invoices that close and fall due, installment purchases, invoice plans, limit requests and the score.
import type { CreditScore, Invoice, LimitRequest, PlanQuote, ScoreFactor } from '@bank/core'
import {
  Reply, addDays, addMonths, dec, fail, money, positive, type Ctx, type InvoiceItem, type InvoiceRec, type PlanRec, type Route,
} from './core'

const CREDITS = new Set(['REFUND', 'CREDIT_CARRIED_IN', 'INVOICE_PLAN'])
const MONTHLY_RATE = 8.9 // revolving, % a month
const PLAN_RATE = 5.9 // installment plans, % a month

export const itemSigned = (i: InvoiceItem) => (CREDITS.has(i.kind) ? -i.cents : i.kind === 'PAYMENT' ? 0 : i.cents)

export function figures(inv: InvoiceRec) {
  const total = Math.max(0, inv.items.reduce((a, i) => a + itemSigned(i), 0))
  const paid = inv.items.filter((i) => i.kind === 'PAYMENT').reduce((a, i) => a + i.cents, 0)
  return { total, paid, remaining: Math.max(0, total - paid) }
}

const open = (c: Ctx) => c.s.invoices.find((i) => i.status === 'OPEN')

export function creditUsed(c: Ctx) {
  const billed = c.s.invoices.filter((i) => i.status !== 'PAID').reduce((a, i) => a + figures(i).remaining, 0)
  return billed + upcoming(c)
}
const upcoming = (c: Ctx) => c.s.plans.reduce((a, p) => a + (p.installments - p.billed) * p.installmentCents, 0)

/** Closes the invoice that is open (its closing day came) and opens the next one, with the installments due in it. */
export function closeInvoice(c: Ctx) {
  const cur = open(c)
  const credit = c.s.credit
  if (!cur || !credit) return
  cur.status = figures(cur).remaining === 0 ? 'PAID' : 'CLOSED'
  const closing = addMonths(cur.closing, 1, credit.closingDay)
  const next: InvoiceRec = { id: c.uid('inv'), status: 'OPEN', closing, due: addDays(closing, 10), items: [] }
  for (const p of c.s.plans) {
    if (p.billed >= p.installments) continue
    p.billed++
    next.items.push({ kind: 'PURCHASE', cents: p.installmentCents, description: `${p.description} (${p.billed}/${p.installments})`, at: c.iso() })
  }
  c.s.invoices.push(next)
  if (cur.status === 'CLOSED') c.notify('CREDIT', 'Fatura fechada', `Sua fatura fechou: ${dec(figures(cur).remaining).replace('.', ',')} reais, vence em ${cur.due.split('-').reverse().join('/')}.`)
}

/** The calendar moves the invoices along: closing days that passed, due dates missed. */
export function refresh(c: Ctx) {
  if (!c.s.credit) return
  const today = c.today()
  for (let guard = 0; guard < 24; guard++) {
    const cur = open(c)
    if (!cur || cur.closing > today) break
    closeInvoice(c)
  }
  for (const inv of c.s.invoices) {
    if (inv.status === 'CLOSED' && inv.due < today) markOverdue(c, inv)
  }
}

function markOverdue(c: Ctx, inv: InvoiceRec) {
  const { remaining } = figures(inv)
  inv.status = 'OVERDUE'
  if (remaining <= 0) return
  inv.items.push({ kind: 'FINE', cents: Math.round(remaining * 0.02), description: 'Multa por atraso (2%)', at: c.iso() })
  inv.items.push({ kind: 'INTEREST', cents: Math.round(remaining * 0.01), description: 'Juros de mora (1% ao mês)', at: c.iso() })
  c.notify('CREDIT', 'Fatura vencida', 'Sua fatura venceu. Pague para evitar mais juros.')
}

/** A purchase on the credit card: the whole amount takes limit; the first installment goes on the open invoice. */
export function creditPurchase(c: Ctx, o: { cents: number; merchant: string; installments: number }): { ok: true } | { ok: false; reason: string; code: string } {
  const credit = c.s.credit
  if (!credit) return { ok: false, reason: 'NO_CREDIT_LINE', code: '57' }
  refresh(c)
  if (credit.limitCents - creditUsed(c) < o.cents) return { ok: false, reason: 'INSUFFICIENT_LIMIT', code: '51' }
  const cur = open(c)!
  const n = Math.max(1, o.installments)
  const per = Math.floor(o.cents / n)
  if (n === 1) {
    cur.items.push({ kind: 'PURCHASE', cents: o.cents, description: o.merchant, at: c.iso() })
  } else {
    const plan: PlanRec = { id: c.uid('plan'), description: o.merchant, totalCents: per * n, installments: n, billed: 1, installmentCents: per, at: c.iso() }
    c.s.plans.push(plan)
    cur.items.push({ kind: 'PURCHASE', cents: per + (o.cents - per * n), description: `${o.merchant} (1/${n})`, at: c.iso() })
  }
  return { ok: true }
}

/** Pays part or all of an invoice from the checking account. */
export function payInvoice(c: Ctx, inv: InvoiceRec, amount: number) {
  c.assertCanSpend(amount)
  inv.items.push({ kind: 'PAYMENT', cents: amount, description: 'Pagamento da fatura', at: c.iso() })
  c.post({ type: 'CREDIT_INVOICE_PAYMENT', direction: 'DEBIT', cents: amount, counterparty: 'Cartão de crédito', description: `Fatura de ${inv.closing.split('-').reverse().join('/')}` })
  if (inv.status !== 'OPEN' && figures(inv).remaining === 0) inv.status = 'PAID'
  c.notify('CREDIT', 'Fatura paga', `Você pagou ${dec(amount).replace('.', ',')} reais da fatura do cartão.`)
}

const line = (c: Ctx) => {
  const credit = c.s.credit ?? fail(404, 'NOT_FOUND')
  const used = creditUsed(c)
  return { id: credit.id, status: 'ACTIVE', limit: money(credit.limitCents), used: money(used), available: money(credit.limitCents - used), closing_day: credit.closingDay, monthly_interest_rate: MONTHLY_RATE, upcoming_installments: money(upcoming(c)) }
}

const invoiceView = (inv: InvoiceRec, detail = false): Invoice => {
  const f = figures(inv)
  const minimum = Math.min(f.remaining, Math.max(5000, Math.round(f.total * 0.15)))
  return {
    id: inv.id, status: inv.status, closing_date: inv.closing, due_date: inv.due, total: money(f.total), paid: money(f.paid), remaining: money(f.remaining),
    ...(f.remaining > 0 ? { minimum_payment: money(minimum) } : {}),
    ...(detail ? { items: inv.items.map((i) => ({ kind: i.kind, amount: money(i.cents), description: i.description, occurred_at: i.at })) } : {}),
  }
}

/** Fixed installments (Price table) at the plan rate. */
const pmt = (principal: number, n: number) => {
  const r = PLAN_RATE / 100
  return Math.round((principal * r) / (1 - (1 + r) ** -n))
}

export function score(c: Ctx): CreditScore {
  const paidOnTime = c.s.invoices.filter((i) => i.status === 'PAID').length
  const overdue = c.s.invoices.some((i) => i.status === 'OVERDUE')
  const limit = c.s.credit?.limitCents ?? 1
  const usedPct = Math.round((creditUsed(c) / limit) * 100)
  const months = Math.max(0, Math.floor((c.now() - Date.parse(c.s.account.openedAt)) / (30 * 86_400_000)))
  const plansTaken = c.s.invoices.filter((i) => i.items.some((x) => x.kind === 'INVOICE_PLAN')).length
  const factors: ScoreFactor[] = [
    { code: 'PAYMENT_HISTORY', points: Math.min(150, paidOnTime * 70), value: paidOnTime },
    { code: 'LATE_PAYMENTS', points: 0, value: 0 },
    { code: 'OVERDUE_NOW', points: overdue ? -150 : 0, value: overdue ? 1 : 0 },
    { code: 'UTILIZATION', points: usedPct <= 30 ? 60 : usedPct <= 60 ? 0 : -60, value: usedPct },
    { code: 'RELATIONSHIP', points: Math.min(40, months * 10), value: months },
    { code: 'INVOICE_PLANS', points: -30 * plansTaken, value: plansTaken },
  ]
  const total = Math.max(0, Math.min(1000, 500 + factors.reduce((a, f) => a + f.points, 0)))
  const band = total < 400 ? 'LOW' : total < 600 ? 'FAIR' : total < 800 ? 'GOOD' : 'EXCELLENT'
  return { score: total, band, factors, auto_increase_bp: band === 'LOW' ? 0 : band === 'FAIR' ? 2000 : 5000 }
}

export const creditRoutes: Route[] = [
  ['GET', '/v1/accounts/:id/credit', (c) => { refresh(c); c.save(); return line(c) }],
  ['POST', '/v1/accounts/:id/credit', (c, r) => c.once(r.headers['idempotency-key'], () => {
    if (c.s.credit) fail(409, 'CREDIT_LINE_EXISTS')
    const day = Math.min(28, Math.max(1, Number(r.body.closing_day) || 10))
    c.s.credit = { id: c.uid('cl'), limitCents: 100_000, closingDay: day, rate: MONTHLY_RATE }
    const today = c.today()
    let closing = addMonths(today, 0, day)
    if (closing <= today) closing = addMonths(today, 1, day)
    c.s.invoices.push({ id: c.uid('inv'), status: 'OPEN', closing, due: addDays(closing, 10), items: [] })
    c.notify('CREDIT', 'Crédito ativado', 'Seu cartão de crédito está pronto, com limite de R$ 1.000,00.')
    c.save()
    return line(c)
  })],
  ['GET', '/v1/accounts/:id/credit/invoices', (c) => {
    refresh(c)
    c.save()
    return { invoices: [...c.s.invoices].sort((a, b) => (a.closing < b.closing ? 1 : -1)).map((i) => invoiceView(i)) }
  }],
  ['GET', '/v1/accounts/:id/credit/invoices/:iid', (c, r) => {
    refresh(c)
    const inv = c.s.invoices.find((i) => i.id === r.params.iid)
    return inv ? invoiceView(inv, true) : fail(404, 'NOT_FOUND')
  }],
  ['POST', '/v1/accounts/:id/credit/invoices/:iid/payments', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const inv = c.s.invoices.find((i) => i.id === r.params.iid) ?? fail(404, 'NOT_FOUND')
    if (inv.status === 'PAID') fail(422, 'INVOICE_NOT_PAYABLE')
    const amount = positive(r.body.amount)
    const f = figures(inv)
    if (amount > f.remaining) fail(422, 'PAYMENT_TOO_LARGE')
    payInvoice(c, inv, amount)
    c.save()
    return new Reply(204)
  })],
  ['GET', '/v1/accounts/:id/credit/invoices/:iid/plans', (c, r) => {
    const inv = c.s.invoices.find((i) => i.id === r.params.iid) ?? fail(404, 'NOT_FOUND')
    const { remaining } = figures(inv)
    if (inv.status !== 'CLOSED') fail(422, 'INVOICE_NOT_PLANNABLE')
    if (remaining < 10_000) fail(422, 'INVOICE_TOO_SMALL')
    const quotes: PlanQuote[] = []
    for (let n = 2; n <= 12; n++) {
      const per = pmt(remaining, n)
      quotes.push({ installments: n, installment: money(per), total: money(per * n), interest: money(per * n - remaining), monthly_rate: PLAN_RATE, annual_cost: Math.round(((1 + PLAN_RATE / 100) ** 12 - 1) * 10_000) / 100 })
    }
    return { quotes }
  }],
  ['POST', '/v1/accounts/:id/credit/invoices/:iid/plans', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const inv = c.s.invoices.find((i) => i.id === r.params.iid) ?? fail(404, 'NOT_FOUND')
    const { remaining } = figures(inv)
    if (inv.status !== 'CLOSED') fail(422, 'INVOICE_NOT_PLANNABLE')
    if (remaining < 10_000) fail(422, 'INVOICE_TOO_SMALL')
    const n = Number(r.body.installments)
    if (!Number.isInteger(n) || n < 2 || n > 12) fail(400, 'INVALID_REQUEST', 'Escolha de 2 a 12 parcelas.')
    const per = pmt(remaining, n)
    inv.items.push({ kind: 'INVOICE_PLAN', cents: remaining, description: `Parcelamento em ${n}x`, at: c.iso() })
    inv.status = 'PAID'
    const cur = open(c)!
    cur.items.push({ kind: 'PURCHASE', cents: per, description: `Parcelamento da fatura (1/${n})`, at: c.iso() })
    c.s.plans.push({ id: c.uid('plan'), description: 'Parcelamento da fatura', totalCents: per * n, installments: n, billed: 1, installmentCents: per, at: c.iso() })
    c.notify('CREDIT', 'Fatura parcelada', `Sua fatura foi parcelada em ${n}x de ${dec(per).replace('.', ',')} reais.`)
    c.save()
    return new Reply(204)
  })],
  ['GET', '/v1/accounts/:id/credit/installments', (c) => ({
    plans: c.s.plans.map((p) => ({ description: p.description, total: money(p.totalCents), installments: p.installments, billed: p.billed, installment_amount: money(p.installmentCents), remaining: money((p.installments - p.billed) * p.installmentCents), purchased_at: p.at })),
  })],
  ['GET', '/v1/accounts/:id/credit/score', (c) => (c.s.credit ? score(c) : fail(404, 'NOT_FOUND'))],
  ['GET', '/v1/accounts/:id/credit/limit-requests', (c) => ({ requests: [...c.s.limitRequests].sort((a, b) => (a.created_at < b.created_at ? 1 : -1)) })],
  ['POST', '/v1/accounts/:id/credit/limit', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const credit = c.s.credit ?? fail(404, 'NOT_FOUND')
    refresh(c)
    const requested = positive(r.body.amount)
    if (c.s.limitRequests.some((x) => x.status === 'IN_REVIEW')) fail(409, 'LIMIT_REQUEST_IN_REVIEW')
    if (requested < creditUsed(c)) fail(422, 'LIMIT_BELOW_USED')
    const sc = score(c)
    const base = { id: c.uid('lim'), account_id: c.s.account.id, current_limit: money(credit.limitCents), requested: money(requested), decided_by: '', created_at: c.iso(), score: sc.score }
    let rec: LimitRequest
    if (c.s.invoices.some((i) => i.status === 'OVERDUE')) {
      rec = { ...base, status: 'REJECTED', granted: money(credit.limitCents), reason: 'HAS_OVERDUE_INVOICE', decided_at: c.iso() }
    } else if (requested <= credit.limitCents || requested <= credit.limitCents * (1 + sc.auto_increase_bp / 10_000)) {
      credit.limitCents = requested
      rec = { ...base, status: 'APPROVED', granted: money(requested), reason: '', decided_by: 'AUTOMATIC', decided_at: c.iso() }
      c.notify('CREDIT', 'Limite atualizado', `Seu limite agora é ${dec(requested).replace('.', ',')} reais.`)
    } else {
      rec = { ...base, status: 'IN_REVIEW', granted: money(0), reason: '' }
    }
    c.s.limitRequests.push(rec)
    c.save()
    return rec
  })],
  ['POST', '/v1/sandbox/accounts/:id/credit/cycle', (c, r) => {
    if (!c.s.credit) fail(404, 'NOT_FOUND')
    if (r.body.action === 'CLOSE') closeInvoice(c)
    else if (r.body.action === 'EXPIRE') {
      const closed = c.s.invoices.find((i) => i.status === 'CLOSED')
      if (closed) { closed.due = addDays(c.today(), -1); markOverdue(c, closed) }
    }
    c.save()
    return new Reply(204)
  }],
]
