import { formatBRL, monthLabel, parseBRL, shiftMonth } from '@bank/core'
import { displayDate, paymentDate, todaySP } from './boletos'
import { date, dateTime } from './queries'

describe('currency formatting and parsing', () => {
  it('formats Money objects, strings, negatives, and missing values', () => {
    expect(formatBRL({ amount: '1234.56', currency: 'BRL' })).toBe('R$ 1.234,56')
    expect(formatBRL('0.5')).toBe('R$ 0,50')
    expect(formatBRL('-42.10')).toBe('-R$ 42,10')
    expect(formatBRL(undefined)).toBe('—')
  })

  it('parses Brazilian currency inputs and rejects invalid ones', () => {
    expect(parseBRL('R$ 1.500,75')).toBe('1500.75')
    expect(parseBRL('25,5')).toBe('25.50')
    expect(parseBRL('100')).toBe('100.00')
    expect(parseBRL('')).toBeNull()
    expect(parseBRL('0,00')).toBeNull()
    expect(parseBRL('-10,00')).toBeNull()
    expect(parseBRL('abc')).toBeNull()
  })
})

describe('date and month formatting', () => {
  it('formats civil dates and timestamps without timezone drift', () => {
    expect(date('2026-07-04')).toBe('04/07/2026')
    expect(date('')).toBe('—')
    expect(displayDate('2026-12-26')).toBe('26/12/2026')
    expect(paymentDate('26/12/2026')).toBe('2026-12-26')
    expect(paymentDate('31/02/2026')).toBeNull()
    expect(todaySP(new Date('2026-12-27T02:30:00Z'))).toBe('2026-12-26')
  })

  it('formats dateTime as dd/mm hh:mm', () => {
    const formatted = dateTime(new Date(2026, 8, 9, 8, 5).toISOString())
    expect(formatted).toMatch(/^09\/09,? 08:05$/)
  })

  it('formats and shifts YYYY-MM month labels', () => {
    expect(monthLabel('2026-01')).toMatch(/janeiro/i)
    expect(shiftMonth('2026-01', -1)).toBe('2025-12')
    expect(shiftMonth('2026-12', 1)).toBe('2027-01')
  })
})
