// Boletos: issue a test boleto (sandbox), look one up by its digitable line, pay now or schedule.
import type { BoletoPayment, BoletoQuote } from '@bank/core'
import { Reply, dec, fail, money, positive, type BoletoPaymentRec, type BoletoRec, type Ctx, type Route } from './core'

const digits = (s: string) => s.replace(/\D/g, '')

/** A 47-digit digitable line (5.5 5.6 5.6 1 14), numbered from the bank's counter. */
export function newLine(c: Ctx, cents: number, due: string): string {
  const n = String(++c.s.seq * 7_919_137).padStart(30, '3').slice(-30)
  const days = String(Math.max(0, Math.round((Date.parse(`${due}T12:00:00Z`) - Date.parse('1997-10-07T12:00:00Z')) / 86_400_000)) % 10000).padStart(4, '0')
  return `34191${n.slice(0, 5)}${n.slice(5, 10)}${n.slice(10, 16)}${n.slice(16, 21)}${n.slice(21, 27)}${n[27]}${days}${String(cents).padStart(10, '0')}`
}

export const formatLine = (l: string) => `${l.slice(0, 5)}.${l.slice(5, 10)} ${l.slice(10, 15)}.${l.slice(15, 21)} ${l.slice(21, 26)}.${l.slice(26, 32)} ${l[32]} ${l.slice(33)}`

export function issueBoleto(c: Ctx, o: { cents: number; due: string; payee: string; behavior: BoletoRec['behavior'] }): BoletoRec {
  const line = newLine(c, o.cents, o.due)
  const b: BoletoRec = { line, payee: o.payee, document: '61.695.***/0001-**', bank: 'Banco Exemplo', due: o.due, cents: o.cents, behavior: o.behavior }
  c.s.boletos.push(b)
  return b
}

function quote(c: Ctx, raw: string): { boleto: BoletoRec; view: BoletoQuote } {
  const d = digits(raw)
  if (d.startsWith('8') && d.length >= 44) fail(422, 'UNSUPPORTED_BOLETO')
  const boleto = c.s.boletos.find((b) => b.line === d) ?? fail(422, 'INVALID_BOLETO')
  if (boleto.behavior === 'PAID' || c.s.boletoPayments.some((p) => p.line === d && (p.status === 'COMPLETED' || p.status === 'SCHEDULED'))) fail(422, 'BOLETO_ALREADY_PAID')
  const late = Math.max(0, Math.round((Date.parse(`${c.today()}T12:00:00Z`) - Date.parse(`${boleto.due}T12:00:00Z`)) / 86_400_000))
  if (late > 60) fail(422, 'BOLETO_EXPIRED')
  const fine = late > 0 ? Math.round(boleto.cents * 0.02) : 0
  const interest = late > 0 ? Math.round((boleto.cents * 0.01 * late) / 30) : 0
  return {
    boleto,
    view: {
      line: d, formatted_line: formatLine(d), payee: { name: boleto.payee, document: boleto.document, bank: boleto.bank }, due_date: boleto.due,
      nominal: money(boleto.cents), fine: money(fine), interest: money(interest), total: money(boleto.cents + fine + interest),
    },
  }
}

const view = (p: BoletoPaymentRec): BoletoPayment => ({
  id: p.id, status: p.status, failure_reason: p.failure, payee: { name: p.payee, bank: p.bank }, due_date: p.due, amount: money(p.cents), scheduled_for: p.scheduledFor, created_at: p.at,
})

export const boletoRoutes: Route[] = [
  ['POST', '/v1/sandbox/boletos', (c, r) => {
    const due = String(r.body.due_date || c.today())
    if (!/^\d{4}-\d{2}-\d{2}$/.test(due)) fail(400, 'INVALID_REQUEST', 'Data de vencimento inválida.')
    const b = issueBoleto(c, { cents: positive(r.body.amount), due, payee: String(r.body.payee_name || 'CIA PAULISTA DE ENERGIA').slice(0, 40), behavior: r.body.behavior === 'PAID' ? 'PAID' : r.body.behavior === 'REJECT' ? 'REJECT' : '' })
    c.save()
    return { line: b.line, formatted_line: formatLine(b.line) }
  }],
  ['POST', '/v1/boletos/lookup', (c, r) => quote(c, String(r.body.line ?? '')).view],
  ['GET', '/v1/accounts/:id/boleto-payments', (c) => ({ payments: [...c.s.boletoPayments].sort((a, b) => (a.at < b.at ? 1 : -1)).map(view) })],
  ['POST', '/v1/accounts/:id/boleto-payments', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const { boleto, view: q } = quote(c, String(r.body.line ?? ''))
    const total = boleto.cents === 0 ? positive(r.body.amount) : Number(q.total.amount.replace('.', ''))
    const scheduled = String(r.body.scheduled_for ?? '')
    const rec: BoletoPaymentRec = { id: c.uid('bol'), line: boleto.line, status: 'COMPLETED', failure: '', payee: boleto.payee, bank: boleto.bank, due: boleto.due, cents: total, scheduledFor: c.today(), at: c.iso() }
    if (scheduled && scheduled > c.today()) {
      if (scheduled > boleto.due) fail(422, 'SCHEDULE_AFTER_DUE_DATE')
      rec.status = 'SCHEDULED'
      rec.scheduledFor = scheduled
    } else if (boleto.behavior === 'REJECT') {
      rec.status = 'REJECTED'
      rec.failure = 'o banco do beneficiário recusou o pagamento'
      c.notify('BOLETO', 'Boleto não pago', `O banco do beneficiário recusou o pagamento de ${boleto.payee}.`)
    } else {
      c.assertCanSpend(total, { limits: true })
      c.post({ type: 'BOLETO_PAYMENT', direction: 'DEBIT', cents: total, counterparty: boleto.payee, description: 'Pagamento de boleto' })
      c.spent(total, 'BILLS', boleto.payee)
      c.notify('BOLETO', 'Boleto pago', `Você pagou ${dec(total).replace('.', ',')} reais para ${boleto.payee}.`)
    }
    c.s.boletoPayments.push(rec)
    c.save()
    return view(rec)
  })],
  ['DELETE', '/v1/accounts/:id/boleto-payments/:pid', (c, r) => {
    const p = c.s.boletoPayments.find((x) => x.id === r.params.pid) ?? fail(404, 'NOT_FOUND')
    if (p.status !== 'SCHEDULED') fail(422, 'NOT_FOUND')
    p.status = 'CANCELLED'
    c.save()
    return new Reply(204)
  }],
]
