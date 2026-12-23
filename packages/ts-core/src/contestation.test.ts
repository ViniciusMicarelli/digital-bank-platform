import { describe, expect, it } from 'vitest'
import { contestationIsFinal, contestationStatusLabels, contestationStep, contestationTone, type ContestationStatus } from './types'

// The statuses pix-service really sends (domain/contestation.go).
const backend: ContestationStatus[] = ['REQUESTED', 'BLOCKED', 'ACCEPTING', 'REJECTING', 'EXPIRING', 'RETURNED', 'REJECTED', 'EXPIRED', 'NOT_RECOVERABLE']
const brl = (m: { amount: string }) => `R$ ${m.amount}`
const zero = { amount: '0.00', currency: 'BRL' } as never

describe('contestation statuses', () => {
  it('has a label and a tone for every status the backend sends', () => {
    for (const s of backend) {
      expect(contestationStatusLabels[s], s).toBeTruthy()
      expect(contestationTone[s], s).toBeTruthy()
    }
    expect(Object.keys(contestationStatusLabels).sort()).toEqual([...backend].sort())
  })

  it('knows which ones are settled', () => {
    expect(backend.filter(contestationIsFinal).sort()).toEqual(['EXPIRED', 'NOT_RECOVERABLE', 'REJECTED', 'RETURNED'])
  })

  it('does not show an amount blocked before the block ran', () => {
    const { block } = contestationStep({ status: 'REQUESTED', blocked: zero, returned: zero }, brl)
    expect(block[1]).toBe(false)
    expect(block[0]).not.toContain('0.00')
  })

  it('shows the money step as done only once the money moved', () => {
    const at = (status: ContestationStatus) => contestationStep({ status, blocked: { amount: '10.00', currency: 'BRL' } as never, returned: zero }, brl)
    expect(at('BLOCKED').block).toEqual(['Valor bloqueado: R$ 10.00', true])
    for (const s of ['BLOCKED', 'ACCEPTING', 'REJECTING', 'EXPIRING'] as const) expect(at(s).decision[1], s).toBe(false)
    for (const s of ['RETURNED', 'REJECTED', 'EXPIRED', 'NOT_RECOVERABLE'] as const) expect(at(s).decision[1], s).toBe(true)
  })
})
