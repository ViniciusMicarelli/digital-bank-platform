import { date, dateTime, typeLabels } from './queries'

describe('date', () => {
  it('formats a plain date as dd/mm/yyyy without a timezone shift', () => {
    expect(date('2026-12-23')).toBe('23/12/2026')
    expect(date('2026-01-01')).toBe('01/01/2026')
    expect(date('2026-12-31')).toBe('31/12/2026')
  })
  it('formats a local timestamp', () => {
    expect(date(new Date(2026, 5, 7, 10, 0).toISOString())).toBe('07/06/2026')
  })
  it('an empty value is a dash', () => {
    expect(date('')).toBe('—')
  })
})

describe('dateTime', () => {
  it('shows day/month and hour:minute, zero padded', () => {
    expect(dateTime(new Date(2026, 11, 3, 9, 5).toISOString())).toMatch(/^03\/12,? 09:05$/)
    expect(dateTime(new Date(2026, 0, 31, 23, 59).toISOString())).toMatch(/^31\/01,? 23:59$/)
  })
  it('does not show the year', () => {
    expect(dateTime(new Date(2026, 11, 3, 9, 5).toISOString())).not.toContain('2026')
  })
})

describe('typeLabels', () => {
  it('names the movement types in Portuguese', () => {
    expect(typeLabels.PIX_OUT).toBe('Pix enviado')
    expect(typeLabels.PIX_IN).toBe('Pix recebido')
    expect(typeLabels.SAVINGS_WITHDRAWAL).toBe('Resgate da caixinha')
  })
})
