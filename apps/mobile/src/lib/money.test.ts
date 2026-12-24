import { addBRL, compareBRL, formatBRL, parseBRL } from '@bank/core'

describe('formatBRL (what the app shows)', () => {
  it.each([
    ['0', 'R$ 0,00'],
    ['0.05', 'R$ 0,05'],
    ['12.3', 'R$ 12,30'],
    ['999.99', 'R$ 999,99'],
    ['1234.5', 'R$ 1.234,50'],
    ['1000000', 'R$ 1.000.000,00'],
    ['-15.00', '-R$ 15,00'],
  ])('%s -> %s', (input, out) => {
    expect(formatBRL(input)).toBe(out)
  })
  it('accepts a Money object and a missing value', () => {
    expect(formatBRL({ amount: '10.00', currency: 'BRL' })).toBe('R$ 10,00')
    expect(formatBRL(undefined)).toBe('—')
  })
  it('truncates beyond cents instead of rounding up', () => {
    expect(formatBRL('12.349')).toBe('R$ 12,34')
  })
})

describe('parseBRL (what people type)', () => {
  it.each([
    ['1.234,56', '1234.56'],
    ['10', '10.00'],
    ['0,5', '0.50'],
    ['R$ 99,90', '99.90'],
  ])('%s -> %s', (input, out) => {
    expect(parseBRL(input)).toBe(out)
  })
  it.each(['', 'abc', '0', '-5', '1,2,3'])('rejects %p', (input) => {
    expect(parseBRL(input)).toBeNull()
  })
})

describe('exact arithmetic', () => {
  it('adds without float error', () => {
    expect(addBRL('0.10', '0.20')).toBe('0.30')
    expect(addBRL('-1.50', '0.50')).toBe('-1.00')
  })
  it('compares', () => {
    expect(compareBRL('10.00', '9.99')).toBe(1)
    expect(compareBRL('9.99', '10.00')).toBe(-1)
    expect(compareBRL('0.10', '0.10')).toBe(0)
  })
})
