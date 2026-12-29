import { describe, expect, it } from 'vitest'
import { ApiError } from './client'
import { closureWillCancelItems, isDefinitiveClosureError } from './closure'
import { closureBlockerText } from './types'

describe('closure helpers', () => {
  it('formats all closure blocker codes in pt-BR', () => {
    expect(closureBlockerText({ code: 'BALANCE', amount: { amount: '10.00', currency: 'BRL' } })).toMatchObject({
      route: '/pix?aba=enviar',
    })
    expect(closureBlockerText({ code: 'SAVINGS', count: 2, amount: { amount: '50.00', currency: 'BRL' } })).toMatchObject({
      route: '/caixinhas',
    })
    expect(closureBlockerText({ code: 'CREDIT_DEBT', amount: { amount: '100.00', currency: 'BRL' } })).toMatchObject({
      route: '/credito',
    })
    expect(closureBlockerText({ code: 'UNPAID_INVOICE', amount: { amount: '80.00', currency: 'BRL' } })).toMatchObject({
      title: expect.stringContaining('80,00'),
      route: '/credito',
    })
    expect(closureBlockerText({ code: 'ACCOUNT_BLOCKED', reason: 'Análise de segurança' })).toEqual({
      title: 'A conta está bloqueada',
      action: 'Motivo: Análise de segurança. Entre em contato com o suporte para desbloquear.',
      route: '',
    })
    expect(closureBlockerText({ code: 'ACCOUNT_CLOSED' })).toEqual({
      title: 'Esta conta já está encerrada',
      action: 'Não é possível encerrar uma conta já encerrada.',
      route: '',
    })
    expect(closureBlockerText({ code: 'PAYMENTS_IN_PROGRESS', count: 1 })).toMatchObject({
      route: '/boletos',
    })
  })

  it('formats will_cancel items', () => {
    expect(
      closureWillCancelItems({
        pix_schedules: 2,
        boleto_schedules: 1,
        pix_automatico: 1,
        empty_savings_boxes: 3,
      }),
    ).toEqual([
      '2 Pix agendados',
      '1 boleto agendado',
      '1 autorização de Pix Automático',
      '3 caixinhas vazias',
    ])
  })

  it('distinguishes definitive 4xx errors from uncertain failures', () => {
    expect(isDefinitiveClosureError(new ApiError(409, 'CLOSURE_BLOCKED', 'blocked'))).toBe(true)
    expect(isDefinitiveClosureError(new ApiError(403, 'STEP_UP_REQUIRED', 'step up'))).toBe(true)
    expect(isDefinitiveClosureError(new ApiError(400, 'IDEMPOTENCY_KEY_REQUIRED', 'key'))).toBe(true)
    expect(isDefinitiveClosureError(new ApiError(408, 'TIMEOUT', 'timeout'))).toBe(false)
    expect(isDefinitiveClosureError(new ApiError(429, 'RATE_LIMITED', 'rate'))).toBe(false)
    expect(isDefinitiveClosureError(new ApiError(503, 'RETRY_LATER', 'unavailable'))).toBe(false)
    expect(isDefinitiveClosureError(new Error('network'))).toBe(false)
  })
})
