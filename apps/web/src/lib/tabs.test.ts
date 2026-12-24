import { describe, expect, it } from 'vitest'
import { nextTabIndex, resolveTab } from './tabs'

describe('nextTabIndex', () => {
  it('moves right and wraps to the first tab', () => {
    expect(nextTabIndex('ArrowRight', 0, 3)).toBe(1)
    expect(nextTabIndex('ArrowRight', 2, 3)).toBe(0)
  })
  it('moves left and wraps to the last tab', () => {
    expect(nextTabIndex('ArrowLeft', 2, 3)).toBe(1)
    expect(nextTabIndex('ArrowLeft', 0, 3)).toBe(2)
  })
  it('Home and End jump to the ends', () => {
    expect(nextTabIndex('Home', 2, 4)).toBe(0)
    expect(nextTabIndex('End', 1, 4)).toBe(3)
  })
  it('ignores other keys and empty lists', () => {
    expect(nextTabIndex('Enter', 0, 3)).toBeNull()
    expect(nextTabIndex('ArrowDown', 0, 3)).toBeNull()
    expect(nextTabIndex('ArrowRight', 0, 0)).toBeNull()
  })
  it('a single tab stays put', () => {
    expect(nextTabIndex('ArrowRight', 0, 1)).toBe(0)
    expect(nextTabIndex('ArrowLeft', 0, 1)).toBe(0)
  })
})

describe('resolveTab', () => {
  const ids = ['enviar', 'cobrar', 'pagar'] as const
  it('keeps a valid value', () => {
    expect(resolveTab('pagar', ids)).toBe('pagar')
  })
  it('falls back to the first tab for a missing, empty or unknown value', () => {
    expect(resolveTab(null, ids)).toBe('enviar')
    expect(resolveTab('', ids)).toBe('enviar')
    expect(resolveTab('inexistente', ids)).toBe('enviar')
    expect(resolveTab('__proto__', ids)).toBe('enviar')
  })
})
