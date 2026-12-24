import { describe, expect, it } from 'vitest'
import { loginPath, pathAfterLogin, safeReturnPath } from './returnTo'

describe('safeReturnPath', () => {
  it('accepts same-site paths with search and hash', () => {
    expect(safeReturnPath('/pix?aba=chaves#x')).toBe('/pix?aba=chaves#x')
    expect(safeReturnPath('/')).toBe('/')
  })
  it.each(['', null, undefined, 'pix', 'https://evil.example/', '//evil.example', '/\\evil.example', 'javascript:alert(1)'])('rejects %s', (raw) => {
    expect(safeReturnPath(raw)).toBeNull()
  })
  it.each(['/\t/evil.example', '/\n/evil.example', '/\r/evil.example', '/pix\u0000', '/pix\u007f', '/pi\tx', '/\u001b[31m'])('rejects control characters: %j', (raw) => {
    expect(safeReturnPath(raw)).toBeNull()
  })
  it('a ?voltar= with a control character sends the person home and the login URL does not carry it', () => {
    expect(pathAfterLogin('?voltar=%2F%09%2Fevil.example')).toBe('/')
    expect(loginPath({ pathname: '/pix', search: '?x=%0A' })).toBe(`/entrar?voltar=${encodeURIComponent('/pix?x=%0A')}`)
    expect(loginPath({ pathname: '/\t/evil.example' })).toBe('/entrar')
  })
  it('never returns to the auth pages', () => {
    expect(safeReturnPath('/entrar')).toBeNull()
    expect(safeReturnPath('/entrar?voltar=/pix')).toBeNull()
    expect(safeReturnPath('/criar-conta')).toBeNull()
    expect(safeReturnPath('/entrarx')).toBe('/entrarx')
  })
})

describe('loginPath', () => {
  it('keeps the route, search and hash that lost the session', () => {
    expect(loginPath({ pathname: '/pix', search: '?aba=chaves', hash: '#a' })).toBe(`/entrar?voltar=${encodeURIComponent('/pix?aba=chaves#a')}`)
  })
  it('the home page needs no return route', () => {
    expect(loginPath({ pathname: '/' })).toBe('/entrar')
  })
  it('does not loop through the login page', () => {
    expect(loginPath({ pathname: '/entrar', search: '?voltar=%2Fpix' })).toBe('/entrar')
  })
})

describe('pathAfterLogin', () => {
  it('opens the saved route', () => {
    expect(pathAfterLogin(`?voltar=${encodeURIComponent('/caixinhas?x=1')}`)).toBe('/caixinhas?x=1')
  })
  it('falls back to the home page when it is missing or unsafe', () => {
    expect(pathAfterLogin('')).toBe('/')
    expect(pathAfterLogin('?voltar=https://evil.example')).toBe('/')
    expect(pathAfterLogin('?voltar=//evil.example')).toBe('/')
  })
})
