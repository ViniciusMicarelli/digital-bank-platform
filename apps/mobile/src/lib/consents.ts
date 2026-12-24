import * as Crypto from 'expo-crypto'
import { api } from './client'

export type ConsentScope = 'BALANCE' | 'STATEMENT' | 'CARDS_MASKED'
export type ConsentStatus = 'ACTIVE' | 'REVOKED' | 'EXPIRED'
export type ConsentFilter = 'ALL' | ConsentStatus

export interface ConsentApp {
  id: string
  name: string
  description: string
  scopes: ConsentScope[]
  simulated: boolean
}

export interface Consent {
  id: string
  app: { id: string; name: string; simulated: boolean }
  account_id: string
  scopes: ConsentScope[]
  status: ConsentStatus
  created_at: string
  expires_at: string
  revoked_at: string | null
  last_access_at: string | null
  access_count: number
  simulated: boolean
  token?: string
}

export interface ConsentEvent {
  seq: number
  action: 'GRANTED' | 'ACCESS' | 'REVOKED' | 'EXPIRED'
  scope?: ConsentScope
  at: string
}

export interface GrantConsentInput {
  appId: string
  accountId: string
  scopes: ConsentScope[]
  expiresInDays: number
}

export const SCOPE_LABELS: Record<ConsentScope, string> = {
  BALANCE: 'Saldo',
  STATEMENT: 'Extrato',
  CARDS_MASKED: 'Cartões (4 últimos dígitos)',
}

export const STATUS_META: Record<ConsentStatus, { label: string; tone: 'green' | 'red' | 'slate' }> = {
  ACTIVE: { label: 'Ativo', tone: 'green' },
  REVOKED: { label: 'Revogado', tone: 'red' },
  EXPIRED: { label: 'Expirado', tone: 'slate' },
}

export const EVENT_LABELS: Record<ConsentEvent['action'], string> = {
  GRANTED: 'Consentimento concedido',
  ACCESS: 'Leitura realizada',
  REVOKED: 'Consentimento revogado',
  EXPIRED: 'Consentimento expirado',
}

export function filterConsents(consents: Consent[], filter: ConsentFilter): Consent[] {
  if (filter === 'ALL') return consents
  return consents.filter((c) => c.status === filter)
}

export function validateGrantInput(input: GrantConsentInput): string | null {
  if (!input.appId.trim()) return 'Selecione um aplicativo.'
  if (!input.accountId.trim()) return 'Nenhuma conta disponível.'
  if (!Number.isInteger(input.expiresInDays) || input.expiresInDays < 1 || input.expiresInDays > 90) {
    return 'O prazo deve ser entre 1 e 90 dias.'
  }
  if (input.scopes.length === 0) return 'Selecione pelo menos uma permissão.'
  return null
}

export async function fetchConsents(): Promise<Consent[]> {
  return (await api<{ consents: Consent[] }>('GET', '/v1/consents')).consents
}

export async function fetchConsentApps(): Promise<ConsentApp[]> {
  return (await api<{ apps: ConsentApp[] }>('GET', '/v1/consent-apps')).apps
}

export async function fetchConsentEvents(id: string): Promise<ConsentEvent[]> {
  return (await api<{ events: ConsentEvent[] }>('GET', `/v1/consents/${id}/events`)).events
}

export async function grantConsent(input: GrantConsentInput, stepUp: string): Promise<Consent> {
  const err = validateGrantInput(input)
  if (err) throw new Error(err)
  return api<Consent>('POST', '/v1/consents', {
    body: {
      app_id: input.appId,
      account_id: input.accountId,
      scopes: input.scopes,
      expires_in_days: input.expiresInDays,
    },
    stepUp,
    idempotent: Crypto.randomUUID(),
  })
}

export async function revokeConsent(id: string): Promise<Consent> {
  return api<Consent>('POST', `/v1/consents/${id}/revoke`, {
    idempotent: Crypto.randomUUID(),
  })
}
