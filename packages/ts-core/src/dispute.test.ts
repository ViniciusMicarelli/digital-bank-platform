import { describe, expect, it } from 'vitest'
import { disputeProgress } from './types'

describe('disputeProgress', () => {
  it('reads each step of a dispute to the customer', () => {
    expect(disputeProgress({ status: 'OPEN' })).toMatchObject({ tone: 'amber', label: 'em análise' })
    expect(disputeProgress({ status: 'LOST' })).toMatchObject({ tone: 'red', label: 'recusada' })
    expect(disputeProgress({ status: 'WON' })).toMatchObject({ tone: 'green', label: 'estornada' })
    expect(disputeProgress({ status: 'WON', case_stage: 'CHARGEBACK_DECIDED' })).toMatchObject({ label: 'estornada' })
    expect(disputeProgress({ status: 'WON', case_stage: 'REPRESENTMENT' })).toMatchObject({ tone: 'amber', label: 'reapresentada pelo estabelecimento' })
    expect(disputeProgress({ status: 'WON', case_stage: 'ARBITRATION' })).toMatchObject({ tone: 'amber', label: 'em arbitragem' })
  })

  it('a final decision never takes the refund back from the customer', () => {
    expect(disputeProgress({ status: 'WON', case_stage: 'FINAL', final_outcome: 'WON' })).toMatchObject({ tone: 'green', label: 'estorno definitivo' })
    const lost = disputeProgress({ status: 'WON', case_stage: 'FINAL', final_outcome: 'LOST' })
    expect(lost).toMatchObject({ tone: 'green', label: 'estorno mantido' })
    expect(lost.note).toContain('banco assumiu o prejuízo')
  })
})
