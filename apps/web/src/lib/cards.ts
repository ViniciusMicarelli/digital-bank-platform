import type { Card, CardControlsPatch, CardSecurityControls } from '@bank/core'
import { api } from './api'

export function normalizeMonthlyLimitCents(value: number | null | undefined): number | null {
  return typeof value === 'number' && value > 0 ? value : null
}

/**
 * Resolves the current security controls for a card, supporting both the
 * new `security_controls` / top-level fields and the legacy `controls` shape.
 */
export function resolveCardSecurityControls(card: Card): CardSecurityControls {
  const sc = card.security_controls
  const legacyCents = card.monthly_limit
    ? Math.round(Number(card.monthly_limit.amount.amount) * 100)
    : null
  const rawLimit =
    sc?.monthly_spend_limit_cents !== undefined
      ? sc.monthly_spend_limit_cents
      : card.monthly_spend_limit_cents !== undefined
        ? card.monthly_spend_limit_cents
        : legacyCents
  return {
    frozen: sc?.frozen ?? card.frozen ?? card.status === 'BLOCKED',
    allow_online: sc?.allow_online ?? card.controls.online,
    allow_international: sc?.allow_international ?? card.controls.international,
    allow_contactless: sc?.allow_contactless ?? card.controls.contactless,
    monthly_spend_limit_cents: normalizeMonthlyLimitCents(rawLimit),
  }
}

/**
 * Updates security controls and/or monthly spend limit for a card via
 * `PATCH /v1/cards/{id}/controls`.
 */
export function updateCardControls(
  cardId: string,
  patch: CardControlsPatch,
): Promise<CardSecurityControls | void> {
  return api<CardSecurityControls | void>('PATCH', `/v1/cards/${cardId}/controls`, {
    body: patch,
  })
}
