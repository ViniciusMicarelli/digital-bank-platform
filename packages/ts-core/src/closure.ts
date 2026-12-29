import { ApiError } from './client'
import type { ClosureCheck } from './types'

/** Formats what the bank will automatically cancel when closing an account. */
export function closureWillCancelItems(wc?: ClosureCheck['will_cancel']): string[] {
  if (!wc) return []
  return [
    wc.pix_schedules && `${wc.pix_schedules} Pix agendado${wc.pix_schedules > 1 ? 's' : ''}`,
    wc.boleto_schedules && `${wc.boleto_schedules} boleto${wc.boleto_schedules > 1 ? 's' : ''} agendado${wc.boleto_schedules > 1 ? 's' : ''}`,
    wc.pix_automatico && `${wc.pix_automatico} autorizaç${wc.pix_automatico > 1 ? 'ões' : 'ão'} de Pix Automático`,
    wc.empty_savings_boxes && `${wc.empty_savings_boxes} caixinha${wc.empty_savings_boxes > 1 ? 's' : ''} vazia${wc.empty_savings_boxes > 1 ? 's' : ''}`,
  ].filter(Boolean) as string[]
}

/**
 * Returns true when an account-closure error is definitive (4xx except 408/429),
 * meaning a new Idempotency-Key should be used on the next attempt.
 * Network errors, 408, 429, and 5xx are uncertain and must keep the same key.
 */
export function isDefinitiveClosureError(err: unknown): boolean {
  if (!(err instanceof ApiError)) return false
  return err.status >= 400 && err.status < 500 && err.status !== 408 && err.status !== 429
}
