import { mergeParams } from '@bank/core'

describe('mergeParams (single helper behind setParams)', () => {
  it('keeps existing params when one changes', () => {
    expect(mergeParams('utm=x&aba=enviar', { aba: 'chaves' }).toString()).toBe('utm=x&aba=chaves')
  })
  it('adds a new key', () => {
    expect(mergeParams('q=1', { aba: 'cobrar' }).toString()).toBe('q=1&aba=cobrar')
  })
  it('null removes a key', () => {
    expect(mergeParams('aba=a&q=1', { q: null }).toString()).toBe('aba=a')
  })
  it('does not mutate its input', () => {
    const current = new URLSearchParams('aba=a')
    mergeParams(current, { aba: 'b' })
    expect(current.toString()).toBe('aba=a')
  })
  it('an empty patch keeps everything', () => {
    expect(mergeParams('a=1&b=2', {}).toString()).toBe('a=1&b=2')
  })
})
