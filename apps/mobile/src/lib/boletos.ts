import { type BoletoPayment, type BoletoQuote } from '@bank/core'

export const todaySP = (now = new Date()) => now.toLocaleDateString('sv-SE', { timeZone: 'America/Sao_Paulo' })

/** The input is a civil date, never the phone's timezone. */
export function paymentDate(input: string): string | null {
  const match = /^(\d{2})\/(\d{2})\/(\d{4})$/.exec(input)
  if (!match) return null
  const iso = `${match[3]}-${match[2]}-${match[1]}`
  const date = new Date(`${iso}T12:00:00Z`)
  return Number.isNaN(date.getTime()) || date.toISOString().slice(0, 10) !== iso ? null : iso
}

export const displayDate = (iso: string) => iso.slice(0, 10).split('-').reverse().join('/')

// Matches payment-service's weekend rule. The backend remains authoritative.
function effectiveDueDate(iso: string): string {
  const date = new Date(`${iso}T12:00:00Z`)
  const day = date.getUTCDay()
  if (day === 6 || day === 0) date.setUTCDate(date.getUTCDate() + (day === 6 ? 2 : 1))
  return date.toISOString().slice(0, 10)
}

export class BoletoValidationError extends Error {}

export interface BoletoSubmission {
  accountId: string
  body: { line: string; scheduled_for?: string }
  /** Retained even for immediate payments to detect a stale confirmation. */
  date: string
}

export function prepareBoleto(accountId: string | undefined, quote: BoletoQuote, input: string, today = todaySP()): BoletoSubmission {
  if (!accountId) throw new BoletoValidationError('Nenhuma conta disponível para pagar.')
  if (quote.nominal.amount === '0.00') throw new BoletoValidationError('Este boleto exige um valor informado. Use o app web para pagá-lo.')
  const date = paymentDate(input)
  if (!date) throw new BoletoValidationError('Informe uma data válida no formato DD/MM/AAAA.')
  if (date < today) throw new BoletoValidationError('A data do pagamento não pode estar no passado.')
  if (date > today) {
    const limit = new Date(`${today}T12:00:00Z`)
    limit.setUTCFullYear(limit.getUTCFullYear() + 1)
    if (date > limit.toISOString().slice(0, 10)) throw new BoletoValidationError('Agende até um ano à frente.')
    if (quote.due_date && date > effectiveDueDate(quote.due_date)) throw new BoletoValidationError('Agende até o vencimento do boleto (ou a segunda-feira seguinte se cair no fim de semana).')
  }
  return { accountId, date, body: { line: quote.line, ...(date > today ? { scheduled_for: date } : {}) } }
}

export function boletoFingerprint(submission: BoletoSubmission): string {
  return JSON.stringify([submission.accountId, submission.body.line, submission.date])
}

export const boletoStatus: Record<string, string> = {
  COMPLETED: 'Pago', SCHEDULED: 'Agendado', CANCELLED: 'Cancelado', FAILED: 'Recusado', REJECTED: 'Não pago',
  CREATED: 'Em processamento', FUNDS_RESERVED: 'Em processamento', SENT_TO_CLEARING: 'Em processamento',
}

export function boletoOutcome(payment: BoletoPayment): { text: string; tone: 'green' | 'red' | 'brand' | 'amber' } {
  switch (payment.status) {
    case 'COMPLETED': return { text: 'Boleto pago', tone: 'green' }
    case 'SCHEDULED': return { text: `Boleto agendado para ${displayDate(payment.scheduled_for)}`, tone: 'brand' }
    case 'FAILED': case 'REJECTED': return { text: `Boleto não pago${payment.failure_reason ? `: ${payment.failure_reason}` : ''}`, tone: 'red' }
    case 'CANCELLED': return { text: 'Agendamento cancelado', tone: 'amber' }
    default: return { text: 'Pagamento em processamento. Acompanhe em Pagamentos.', tone: 'amber' }
  }
}
