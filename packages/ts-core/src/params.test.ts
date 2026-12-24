import { describe, expect, it } from 'vitest'
import { mergeParams } from './params'

describe('mergeParams', () => {
  it('keeps the existing params and sets the new one', () => {
    expect(mergeParams(new URLSearchParams('utm=x&aba=enviar'), { aba: 'chaves' }).toString()).toBe('utm=x&aba=chaves')
  })
  it('adds a key that was not there', () => {
    expect(mergeParams('q=1', { aba: 'cobrar' }).toString()).toBe('q=1&aba=cobrar')
  })
  it('removes a key when the value is null', () => {
    expect(mergeParams('aba=a&q=1', { q: null }).toString()).toBe('aba=a')
  })
  it('applies several changes at once', () => {
    expect(mergeParams('a=1', { a: '2', b: '3', c: null }).toString()).toBe('a=2&b=3')
  })
  it('does not mutate the params it receives', () => {
    const current = new URLSearchParams('aba=a')
    mergeParams(current, { aba: 'b' })
    expect(current.toString()).toBe('aba=a')
  })
  it('an empty patch returns an equal copy', () => {
    const current = new URLSearchParams('aba=a&x=1')
    const next = mergeParams(current, {})
    expect(next).not.toBe(current)
    expect(next.toString()).toBe(current.toString())
  })
  it('encodes values', () => {
    expect(mergeParams('', { voltar: '/pix?aba=chaves' }).get('voltar')).toBe('/pix?aba=chaves')
  })
})
