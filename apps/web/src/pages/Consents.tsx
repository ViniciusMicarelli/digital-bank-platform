import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Copy, History, Plus, RefreshCw, Share2, ShieldAlert, XCircle } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { errorMessage } from '@bank/core'
import { dateTimeBR } from '../lib/format'
import { useAccounts } from '../app/queries'
import { useStepUp } from '../components/StepUp'
import {
  Alert,
  Badge,
  Button,
  Empty,
  Field,
  Loading,
  Modal,
  PageTitle,
  Panel,
  Sandbox,
  Select,
  Tabs,
} from '../components/ui'
import { api, newIdempotencyKey } from '../lib/api'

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

const SCOPE_LABELS: Record<ConsentScope, string> = {
  BALANCE: 'Saldo',
  STATEMENT: 'Extrato',
  CARDS_MASKED: 'Cartões (4 últimos dígitos)',
}

const STATUS_META: Record<ConsentStatus, { label: string; tone: 'green' | 'red' | 'slate' }> = {
  ACTIVE: { label: 'Ativo', tone: 'green' },
  REVOKED: { label: 'Revogado', tone: 'red' },
  EXPIRED: { label: 'Expirado', tone: 'slate' },
}

const EVENT_LABELS: Record<ConsentEvent['action'], string> = {
  GRANTED: 'Consentimento concedido',
  ACCESS: 'Leitura realizada',
  REVOKED: 'Consentimento revogado',
  EXPIRED: 'Consentimento expirado',
}

const PANEL_ID = 'consents-tabpanel'

export function ConsentsPage() {
  const qc = useQueryClient()
  const { confirm, modal: stepUpModal } = useStepUp()
  const accounts = useAccounts()
  const [filter, setFilter] = useState<ConsentFilter>('ALL')
  const [grantOpen, setGrantOpen] = useState(false)
  const [eventsTarget, setEventsTarget] = useState<Consent | null>(null)
  const [revokeTarget, setRevokeTarget] = useState<Consent | null>(null)
  const [createdToken, setCreatedToken] = useState<string | null>(null)
  const [copied, setCopied] = useState(false)
  const [actionError, setActionError] = useState('')

  const consentsQuery = useQuery({
    queryKey: ['consents'],
    queryFn: () => api<{ consents: Consent[] }>('GET', '/v1/consents'),
  })

  const appsQuery = useQuery({
    queryKey: ['consent-apps'],
    enabled: grantOpen,
    queryFn: () => api<{ apps: ConsentApp[] }>('GET', '/v1/consent-apps'),
  })

  const eventsQuery = useQuery({
    queryKey: ['consent-events', eventsTarget?.id],
    enabled: !!eventsTarget,
    queryFn: () => api<{ events: ConsentEvent[] }>('GET', `/v1/consents/${eventsTarget!.id}/events`),
  })

  const revokeMutation = useMutation({
    mutationFn: (id: string) =>
      api<Consent>('POST', `/v1/consents/${id}/revoke`, {
        idempotent: newIdempotencyKey(),
      }),
    onSuccess: () => {
      setRevokeTarget(null)
      setActionError('')
      void qc.invalidateQueries({ queryKey: ['consents'] })
    },
    onError: (e) => setActionError(errorMessage(e)),
  })

  const all = consentsQuery.data?.consents ?? []
  const filtered = filter === 'ALL' ? all : all.filter((c) => c.status === filter)

  const copyToken = async () => {
    if (!createdToken) return
    await navigator.clipboard?.writeText(createdToken)
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }

  return (
    <div className="space-y-6">
      <PageTitle
        subtitle="Gerencie o compartilhamento simulado de dados de leitura com aplicativos fictícios."
        action={
          <Button icon={Plus} onClick={() => { setActionError(''); setGrantOpen(true) }}>
            Compartilhar dados
          </Button>
        }
      >
        Consentimentos
      </PageTitle>

      <Sandbox>
        <strong>Simulado:</strong> esta é uma simulação educativa de compartilhamento de dados (não é Open Finance Brasil). Os aplicativos são fictícios, o acesso é somente leitura e você pode revogar a qualquer momento.
      </Sandbox>

      {createdToken && (
        <Panel title="Token de acesso gerado (exibido uma única vez)" icon={Share2}>
          <p className="mb-3 text-sm text-fg-2">
            Copie este token agora para testar chamadas de leitura em <code>/v1/open/*</code>. Por segurança, ele não será exibido novamente.
          </p>
          <div className="flex flex-wrap items-center gap-2 rounded-xl bg-surface-2 px-3 py-2.5">
            <code className="flex-1 break-all text-xs font-semibold text-fg">{createdToken}</code>
            <Button variant="secondary" size="sm" icon={copied ? Check : Copy} onClick={() => void copyToken()}>
              {copied ? 'Copiado' : 'Copiar'}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setCreatedToken(null)}>
              Fechar
            </Button>
          </div>
        </Panel>
      )}

      {actionError && <Alert>{actionError}</Alert>}

      {consentsQuery.isLoading ? (
        <Loading />
      ) : consentsQuery.isError ? (
        <Panel>
          <Alert>Não foi possível carregar os consentimentos.</Alert>
          <div className="mt-4">
            <Button variant="secondary" icon={RefreshCw} onClick={() => void consentsQuery.refetch()}>
              Tentar de novo
            </Button>
          </div>
        </Panel>
      ) : all.length === 0 ? (
        <Panel>
          <Empty icon={Share2}>
            Nenhum consentimento cadastrado ainda. Clique em <strong>Compartilhar dados</strong> para autorizar um aplicativo simulado.
          </Empty>
        </Panel>
      ) : (
        <div className="space-y-4">
          <Tabs
            value={filter}
            onChange={setFilter}
            panelId={PANEL_ID}
            tabs={[
              ['ALL', 'Todos'],
              ['ACTIVE', 'Ativos'],
              ['REVOKED', 'Revogados'],
              ['EXPIRED', 'Expirados'],
            ]}
          />

          <div
            id={PANEL_ID}
            role="tabpanel"
            aria-labelledby={`${PANEL_ID}-tab-${filter}`}
            className="space-y-3"
          >
            {filtered.length === 0 ? (
              <Panel>
                <Empty icon={Share2}>Nenhum consentimento neste filtro.</Empty>
              </Panel>
            ) : (
              filtered.map((c) => {
                const st = STATUS_META[c.status]
                return (
                  <Panel key={c.id}>
                    <div className="flex flex-wrap items-start justify-between gap-4">
                      <div className="space-y-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <h2 className="text-base font-bold text-fg">{c.app.name}</h2>
                          <Badge tone={st.tone}>{st.label}</Badge>
                          <Badge tone="brand">Simulado</Badge>
                        </div>
                        <div className="flex flex-wrap gap-1.5">
                          {c.scopes.map((s) => (
                            <Badge key={s} tone="slate">{SCOPE_LABELS[s] ?? s}</Badge>
                          ))}
                        </div>
                        <p className="text-xs text-muted">
                          Criado em {dateTimeBR(c.created_at)} · Expira em {dateTimeBR(c.expires_at)}
                          {c.revoked_at ? ` · Revogado em ${dateTimeBR(c.revoked_at)}` : ''}
                          {` · Acessos: ${c.access_count}`}
                          {c.last_access_at ? ` · Último acesso: ${dateTimeBR(c.last_access_at)}` : ''}
                        </p>
                      </div>

                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          variant="secondary"
                          size="sm"
                          icon={History}
                          onClick={() => setEventsTarget(c)}
                        >
                          Histórico
                        </Button>
                        {c.status === 'ACTIVE' && (
                          <Button
                            variant="danger"
                            size="sm"
                            icon={XCircle}
                            onClick={() => { setActionError(''); setRevokeTarget(c) }}
                          >
                            Revogar
                          </Button>
                        )}
                      </div>
                    </div>
                  </Panel>
                )
              })
            )}
          </div>
        </div>
      )}

      <GrantConsentModal
        open={grantOpen}
        onClose={() => setGrantOpen(false)}
        apps={appsQuery.data?.apps ?? []}
        appsLoading={appsQuery.isLoading}
        appsError={appsQuery.isError}
        accounts={accounts.data ?? []}
        confirmStepUp={confirm}
        onCreated={(consent) => {
          setGrantOpen(false)
          if (consent.token) setCreatedToken(consent.token)
          void qc.invalidateQueries({ queryKey: ['consents'] })
        }}
      />

      <Modal
        open={!!eventsTarget}
        onClose={() => setEventsTarget(null)}
        title={eventsTarget ? `Histórico — ${eventsTarget.app.name}` : 'Histórico'}
      >
        {eventsQuery.isLoading ? (
          <p className="text-sm text-muted">Carregando eventos…</p>
        ) : eventsQuery.isError ? (
          <Alert>Não foi possível carregar o histórico deste consentimento.</Alert>
        ) : (eventsQuery.data?.events.length ?? 0) === 0 ? (
          <p className="text-sm text-muted">Nenhum evento registrado.</p>
        ) : (
          <ul className="divide-y divide-line">
            {eventsQuery.data!.events.map((ev) => (
              <li key={ev.seq} className="flex items-center justify-between gap-3 py-2.5 text-sm">
                <div>
                  <p className="font-medium text-fg">
                    {EVENT_LABELS[ev.action] ?? ev.action}
                    {ev.scope ? ` (${SCOPE_LABELS[ev.scope] ?? ev.scope})` : ''}
                  </p>
                  <p className="text-xs text-muted">{dateTimeBR(ev.at)}</p>
                </div>
                <Badge tone="slate">#{ev.seq}</Badge>
              </li>
            ))}
          </ul>
        )}
      </Modal>

      <Modal
        open={!!revokeTarget}
        onClose={() => setRevokeTarget(null)}
        title="Revogar consentimento"
      >
        {revokeTarget && (
          <div className="space-y-4">
            <p className="text-sm text-fg-2">
              Ao revogar o consentimento de <strong>{revokeTarget.app.name}</strong> (simulado), o token de leitura deixa de funcionar imediatamente.
            </p>
            {actionError && <Alert>{actionError}</Alert>}
            <div className="flex justify-end gap-2">
              <Button variant="secondary" onClick={() => setRevokeTarget(null)}>Cancelar</Button>
              <Button
                variant="danger"
                loading={revokeMutation.isPending}
                onClick={() => revokeMutation.mutate(revokeTarget.id)}
              >
                Confirmar revogação
              </Button>
            </div>
          </div>
        )}
      </Modal>

      {stepUpModal}
    </div>
  )
}

interface GrantConsentModalProps {
  open: boolean
  onClose: () => void
  apps: ConsentApp[]
  appsLoading: boolean
  appsError: boolean
  accounts: { id: string; branch: string; number: string; status: string }[]
  confirmStepUp: () => Promise<string>
  onCreated: (consent: Consent) => void
}

function GrantConsentModal({
  open,
  onClose,
  apps,
  appsLoading,
  appsError,
  accounts,
  confirmStepUp,
  onCreated,
}: GrantConsentModalProps) {
  const activeAccounts = accounts.filter((a) => a.status === 'ACTIVE')
  const [selectedAppId, setSelectedAppId] = useState('')
  const [selectedAccountId, setSelectedAccountId] = useState('')
  const [scopes, setScopes] = useState<ConsentScope[]>([])
  const [days, setDays] = useState('30')
  const [error, setError] = useState('')

  const app = apps.find((a) => a.id === selectedAppId) ?? apps[0]
  const accountId = selectedAccountId || activeAccounts[0]?.id || accounts[0]?.id || ''
  const availableScopes = app?.scopes ?? []
  const effectiveScopes = scopes.length > 0 ? scopes.filter((s) => availableScopes.includes(s)) : availableScopes

  const createMutation = useMutation({
    mutationFn: async () => {
      if (!app) throw new Error('Selecione um aplicativo.')
      if (!accountId) throw new Error('Nenhuma conta disponível.')
      const expiresInDays = Number(days)
      if (!Number.isInteger(expiresInDays) || expiresInDays < 1 || expiresInDays > 90) {
        throw new Error('O prazo deve ser entre 1 e 90 dias.')
      }
      if (effectiveScopes.length === 0) {
        throw new Error('Selecione pelo menos uma permissão.')
      }
      const stepUp = await confirmStepUp()
      return api<Consent>('POST', '/v1/consents', {
        body: {
          app_id: app.id,
          account_id: accountId,
          scopes: effectiveScopes,
          expires_in_days: expiresInDays,
        },
        stepUp,
        idempotent: newIdempotencyKey(),
      })
    },
    onSuccess: (consent) => {
      setError('')
      setScopes([])
      onCreated(consent)
    },
    onError: (e) => {
      if (e instanceof Error && e.message === 'cancelled') return
      setError(e instanceof Error && !('status' in e) ? e.message : errorMessage(e))
    },
  })

  const toggleScope = (scope: ConsentScope) => {
    const base = effectiveScopes
    setScopes(base.includes(scope) ? base.filter((s) => s !== scope) : [...base, scope])
  }

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault()
    setError('')
    createMutation.mutate()
  }

  return (
    <Modal open={open} onClose={onClose} title="Compartilhar dados (simulado)">
      {appsLoading ? (
        <p className="text-sm text-muted">Carregando aplicativos simulados…</p>
      ) : appsError ? (
        <Alert>Não foi possível carregar os aplicativos disponíveis.</Alert>
      ) : (
        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="flex items-start gap-2 rounded-xl bg-surface-2 p-3 text-xs text-fg-2">
            <ShieldAlert className="mt-0.5 size-4 shrink-0 text-brand-strong" />
            <span>Ambiente simulado: o aplicativo só poderá ler os dados selecionados até a expiração ou revogação.</span>
          </div>

          <Select
            label="Aplicativo (simulado)"
            value={app?.id ?? ''}
            onChange={(e) => {
              setSelectedAppId(e.target.value)
              setScopes([])
            }}
          >
            {apps.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name} — {a.description}
              </option>
            ))}
          </Select>

          <Select
            label="Conta"
            value={accountId}
            onChange={(e) => setSelectedAccountId(e.target.value)}
          >
            {accounts.map((a) => (
              <option key={a.id} value={a.id}>
                Ag {a.branch} · {a.number} ({a.status})
              </option>
            ))}
          </Select>

          <fieldset className="space-y-2">
            <legend className="text-xs font-semibold text-fg-2">Permissões de leitura</legend>
            <div className="space-y-1.5">
              {availableScopes.map((s) => (
                <label key={s} className="flex cursor-pointer items-center gap-2 rounded-xl bg-surface-2 px-3 py-2 text-sm text-fg">
                  <input
                    type="checkbox"
                    checked={effectiveScopes.includes(s)}
                    onChange={() => toggleScope(s)}
                    className="size-4 accent-brand"
                  />
                  <span>{SCOPE_LABELS[s] ?? s}</span>
                </label>
              ))}
            </div>
          </fieldset>

          <Field
            label="Prazo (1 a 90 dias)"
            type="number"
            min={1}
            max={90}
            required
            value={days}
            onChange={(e) => setDays(e.target.value)}
          />

          {error && <Alert>{error}</Alert>}

          <div className="flex justify-end gap-2">
            <Button type="button" variant="secondary" onClick={onClose}>Cancelar</Button>
            <Button type="submit" loading={createMutation.isPending}>Autorizar</Button>
          </div>
        </form>
      )}
    </Modal>
  )
}
