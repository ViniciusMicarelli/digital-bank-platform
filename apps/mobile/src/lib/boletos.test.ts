import { createSubmissionKey, type BoletoPayment, type BoletoQuote } from '@bank/core'
import { boletoFingerprint, boletoOutcome, displayDate, paymentDate, prepareBoleto, todaySP } from './boletos'

const money = (amount: string) => ({ amount, currency: 'BRL' })
const quote: BoletoQuote = {
  line: '12345', formatted_line: '12345', payee: { name: 'Energia', document: '***', bank: 'Banco' },
  due_date: '2026-12-31', nominal: money('89.90'), fine: money('0.00'), interest: money('0.00'), total: money('89.90'),
}
const today = '2026-12-26'
const prepare = (input: string, q = quote) => prepareBoleto('account', q, input, today)

describe('boleto civil dates', () => {
  it('uses Brasília even when the UTC day or year has changed', () => {
    expect(todaySP(new Date('2027-01-01T02:59:59Z'))).toBe('2026-12-31')
    expect(todaySP(new Date('2027-01-01T03:00:00Z'))).toBe('2027-01-01')
  })
  it.each(['', '2026-12-27', '1/1/2027', '31/02/2027', '29/02/2027', '00/12/2026', '15/13/2026', '32/12/2026'])('rejects malformed or impossible date %s', (input) => {
    expect(paymentDate(input)).toBeNull()
  })
  it('accepts leap day and round trips without a timezone shift', () => {
    expect(paymentDate('29/02/2028')).toBe('2028-02-29')
    expect(displayDate('2026-12-31')).toBe('31/12/2026')
    expect(paymentDate(displayDate('2027-01-01'))).toBe('2027-01-01')
  })
})

describe('boleto payment review', () => {
  it('omits scheduled_for for an immediate payment', () => {
    expect(prepare('26/12/2026')).toEqual({ accountId: 'account', date: today, body: { line: quote.line } })
  })
  it('sends the canonical quote line and civil date for scheduling', () => {
    expect(prepare('31/12/2026').body).toEqual({ line: quote.line, scheduled_for: '2026-12-31' })
  })
  it('refuses missing accounts and variable-amount boletos before any request', () => {
    expect(() => prepareBoleto(undefined, quote, '26/12/2026', today)).toThrow('Nenhuma conta')
    expect(() => prepare('26/12/2026', { ...quote, nominal: money('0.00') })).toThrow('valor informado')
  })
  it.each(['25/12/2026', '31/02/2027', '01/01/2027'])('rejects past, invalid or after-due date %s', (input) => {
    expect(() => prepare(input)).toThrow()
  })
  it('allows immediate overdue payments with the quoted charges', () => {
    expect(prepare('26/12/2026', { ...quote, due_date: '2026-12-20' }).body).toEqual({ line: quote.line })
  })
  it.each(['2026-12-26', '2026-12-27'])('allows next Monday for weekend due date %s', (due_date) => {
    expect(prepare('28/12/2026', { ...quote, due_date }).body.scheduled_for).toBe('2026-12-28')
    expect(() => prepare('29/12/2026', { ...quote, due_date })).toThrow('vencimento')
  })
  it('bounds schedules without a due date to one year', () => {
    expect(prepare('26/12/2027', { ...quote, due_date: '' }).body.scheduled_for).toBe('2027-12-26')
    expect(() => prepare('27/12/2027', { ...quote, due_date: '' })).toThrow('um ano')
  })
  it('keeps a retry key, rotating when account, line or date changes or after success', () => {
    let sequence = 0
    const keys = createSubmissionKey(() => `key-${++sequence}`)
    const first = prepare('27/12/2026')
    const key = () => keys.forSubmission(boletoFingerprint(first))
    expect(key()).toBe('key-1')
    expect(key()).toBe('key-1')
    expect(keys.forSubmission(boletoFingerprint({ ...first, accountId: 'other' }))).toBe('key-2')
    expect(keys.forSubmission(boletoFingerprint(prepare('28/12/2026')))).toBe('key-3')
    expect(keys.forSubmission(boletoFingerprint(prepare('28/12/2026', { ...quote, line: '67890' })))).toBe('key-4')
    keys.reset()
    expect(key()).toBe('key-5')
  })
})

describe('payment outcomes', () => {
  const payment = (status: string) => ({ status, scheduled_for: '2026-12-28', failure_reason: 'Saldo insuficiente' }) as BoletoPayment
  it('distinguishes scheduled from paid', () => {
    expect(boletoOutcome(payment('COMPLETED'))).toEqual({ text: 'Boleto pago', tone: 'green' })
    expect(boletoOutcome(payment('SCHEDULED'))).toEqual({ text: 'Boleto agendado para 28/12/2026', tone: 'brand' })
  })
  it.each(['REJECTED', 'FAILED'])('reports %s without a success banner', (status) => {
    expect(boletoOutcome(payment(status))).toEqual({ text: 'Boleto não pago: Saldo insuficiente', tone: 'red' })
  })
  it.each(['CREATED', 'FUNDS_RESERVED', 'SENT_TO_CLEARING', 'UNKNOWN'])('reports %s as processing', (status) => {
    expect(boletoOutcome(payment(status)).tone).toBe('amber')
    expect(boletoOutcome(payment(status)).text).toContain('em processamento')
  })
  it('labels a cancelled replay without claiming a payment', () => {
    expect(boletoOutcome(payment('CANCELLED'))).toEqual({ text: 'Agendamento cancelado', tone: 'amber' })
  })
})
