import { contestationReasons, contestationTextMax, disputeProgress, disputeReasons, errorMessage, formatBRL, type Account, type Dispute, type LimitRequest, type Money, type PixContestation, type Profile } from '@bank/core'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, CreditCard, FileClock, Gauge, HandCoins, Inbox, Landmark, Lock, LockOpen, LogOut, Search, ShieldAlert, ShieldCheck, UserRound, Users, X } from 'lucide-react'
import { useState } from 'react'
import { useMe } from '../app/queries'
import { Brand } from '../components/Brand'
import { ThemeSwitch } from '../components/ThemeSwitch'
import { MoneyField } from '../components/MoneyField'
import { Alert, Badge, Button, Empty, Field, IconTile, Loading, Panel, Select } from '../components/ui'
import { api, logout, newIdempotencyKey } from '../lib/api'
import { cx, dateTimeBR } from '../lib/format'
import { useReveal } from '../lib/motion'
import { TOTP } from './Settings'

interface Review extends Profile { customer_id: string; reviewed_by: string; updated_at: string }
interface CustomerFile { customer_id: string; profile?: Review; accounts: { account: Account; available?: Money }[] }
interface Approval {
  id: string; kind: 'UNBLOCK_ACCOUNT' | 'LIMIT_INCREASE' | 'MANUAL_CREDIT' | 'PIX_CONTESTATION'; target_id: string; reason: string; requested_by: string
  params: Record<string, string>
  status: 'PENDING' | 'APPROVED' | 'EXECUTED' | 'REJECTED' | 'FAILED' | 'EXPIRED'
  decided_by: string; decision_reason: string; failure_reason: string; created_at: string; expires_at: string
  customer_id?: string; account?: Account
  // LIMIT_INCREASE: where the line stands now.
  current_limit?: Money; used?: Money; score?: number
  // PIX_CONTESTATION: the contestation being decided.
  contestation?: PixContestation
}

/** The largest limit one analyst may grant alone (credit-service enforces it). */
const FOUR_EYES_LIMIT = 10_000
const centsToBRL = (minor?: string) => (Number(minor ?? 0) / 100).toFixed(2)
interface AuditEvent { seq: number; actor_id: string; action: string; target_type: string; target_id: string; details: Record<string, string>; at: string }

const actionLabels: Record<string, string> = {
  CUSTOMER_FILE_VIEW: 'Ficha consultada', KYC_APPROVE: 'Cadastro aprovado', KYC_REJECT: 'Cadastro recusado',
  ACCOUNT_BLOCK: 'Conta bloqueada', APPROVAL_REQUESTED: 'Desbloqueio solicitado', APPROVAL_APPROVED: 'Desbloqueio aprovado',
  APPROVAL_REJECTED: 'Desbloqueio recusado', APPROVAL_EXECUTED: 'Conta desbloqueada', APPROVAL_FAILED: 'Desbloqueio falhou',
  APPROVAL_EXPIRED: 'Pedido expirado', DISPUTE_ACCEPT: 'Contestação aceita (estorno)', DISPUTE_REJECT: 'Contestação recusada',
  DISPUTE_REPRESENTMENT: 'Reapresentação registrada', DISPUTE_ARBITRATION_START: 'Arbitragem iniciada', DISPUTE_ARBITRATION_WON: 'Arbitragem a favor do cliente', DISPUTE_ARBITRATION_LOST: 'Arbitragem contra o cliente (banco absorve)',
  PIX_CONTESTATION_ACCEPT: 'Contestação de Pix aceita (devolução)', PIX_CONTESTATION_REJECT: 'Contestação de Pix recusada',
  PIX_CONTESTATION_REQUESTED: 'Decisão de contestação de Pix solicitada',
  LIMIT_APPROVE: 'Aumento de limite aprovado', LIMIT_REJECT: 'Aumento de limite recusado',
}
const actionLabel = (a: string) => actionLabels[a] ?? (a.endsWith('_FAILED') ? `${actionLabels[a.slice(0, -7)] ?? a} (falhou)` : a)
const short = (id: string) => id.slice(0, 8)

const reasons: Record<string, string> = {
  PEP: 'Pessoa politicamente exposta', CPF_IRREGULAR: 'CPF irregular', UNDERAGE: 'Menor de idade',
  DOCUMENTS_NOT_CONFIRMED: 'Documentos não confirmados', FRAUD_SUSPECTED: 'Suspeita de fraude', SANCTIONS: 'Lista de sanções',
}
const statusTone = { APPROVED: 'green', REJECTED: 'red', MANUAL_REVIEW: 'amber', PENDING: 'brand', NOT_STARTED: 'slate' } as const

function Decision({ review, onDone }: { review: Review; onDone: () => void }) {
  const [reason, setReason] = useState('DOCUMENTS_NOT_CONFIRMED')
  const [error, setError] = useState('')
  const decide = useMutation({
    mutationFn: (approve: boolean) => api('POST', `/v1/backoffice/kyc/reviews/${review.customer_id}`, { body: { approve, reason: approve ? '' : reason } }),
    onSuccess: onDone,
    onError: (e) => setError(errorMessage(e)),
  })
  return (
    <Panel title="Decisão" icon={ShieldAlert}>
      <p className="mb-4 text-sm text-fg-2">Motivo da análise: <Badge tone="amber">{reasons[review.kyc_reason] ?? review.kyc_reason}</Badge></p>
      <div className="grid gap-3 sm:grid-cols-[1fr_auto_auto] sm:items-end">
        <Select label="Motivo da recusa" value={reason} onChange={(e) => setReason(e.target.value)}>
          {['DOCUMENTS_NOT_CONFIRMED', 'FRAUD_SUSPECTED', 'SANCTIONS'].map((r) => <option key={r} value={r}>{reasons[r]}</option>)}
        </Select>
        <Button variant="danger" icon={X} loading={decide.isPending} onClick={() => decide.mutate(false)}>Recusar</Button>
        <Button icon={Check} loading={decide.isPending} onClick={() => decide.mutate(true)}>Aprovar</Button>
      </div>
      <div className="mt-3"><Alert>{error}</Alert></div>
    </Panel>
  )
}

/** A goodwill or correction credit: one analyst asks, another approves it. */
function ManualCredit({ accountId, onChange }: { accountId: string; onChange: () => void }) {
  const [open, setOpen] = useState(false)
  const [amount, setAmount] = useState<string | null>(null)
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const [sent, setSent] = useState(false)
  const ask = useMutation({
    mutationFn: () => api('POST', `/v1/backoffice/accounts/${accountId}/credits`, { body: { amount, reason } }),
    onSuccess: () => { setOpen(false); setReason(''); setError(''); setSent(true); onChange() },
    onError: (e) => setError(errorMessage(e)),
  })
  if (!open) {
    return (
      <div className="space-y-2">
        <Button size="sm" variant="ghost" icon={HandCoins} onClick={() => { setSent(false); setOpen(true) }}>Creditar valor na conta</Button>
        {sent && <Alert tone="green">Crédito pedido. Ele entra na conta quando outro analista aprovar.</Alert>}
      </div>
    )
  }
  return (
    <form className="space-y-2 rounded-2xl bg-surface-2 p-3" onSubmit={(e) => { e.preventDefault(); ask.mutate() }}>
      <MoneyField label="Valor do crédito" hint="Até R$ 50.000,00. Outro analista precisa aprovar." onValue={setAmount} />
      <Field label="Motivo (o cliente vê)" maxLength={140} value={reason} onChange={(e) => setReason(e.target.value)} />
      <Alert>{error}</Alert>
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={!amount || !reason.trim()} loading={ask.isPending}>Pedir crédito</Button>
        <Button type="button" size="sm" variant="ghost" onClick={() => setOpen(false)}>Cancelar</Button>
      </div>
    </form>
  )
}

function AccountRow({ item, onChange }: { item: CustomerFile['accounts'][number]; onChange: () => void }) {
  const a = item.account
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const [sent, setSent] = useState(false)
  const blocking = a.status === 'ACTIVE'
  const act = useMutation({
    mutationFn: () => api('POST', `/v1/backoffice/accounts/${a.id}/${blocking ? 'block' : 'unblock'}`, { body: { reason } }),
    onSuccess: () => { setReason(''); setError(''); setSent(!blocking); onChange() },
    onError: (e) => setError(errorMessage(e)),
  })
  return (
    <li className="space-y-3 py-4">
      <div className="flex items-center gap-3">
        <IconTile icon={Landmark} tone={a.status === 'ACTIVE' ? 'brand' : 'red'} />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-semibold text-fg">Ag {a.branch} · Conta {a.number}</p>
          <p className="text-xs text-muted">Saldo {formatBRL(item.available)} · aberta em {dateTimeBR(a.opened_at)}</p>
        </div>
        <Badge tone={a.status === 'ACTIVE' ? 'green' : 'red'}>{a.status === 'ACTIVE' ? 'Ativa' : a.status === 'BLOCKED' ? 'Bloqueada' : 'Encerrada'}</Badge>
      </div>
      {a.status !== 'CLOSED' && (
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-56 flex-1">
            <Field label={blocking ? 'Motivo do bloqueio' : 'Motivo do desbloqueio'} value={reason} onChange={(e) => setReason(e.target.value)}
              hint={blocking ? undefined : 'Outro analista precisa aprovar o desbloqueio.'} />
          </div>
          <Button variant={blocking ? 'danger' : 'secondary'} icon={blocking ? Lock : LockOpen}
            disabled={!reason.trim()} loading={act.isPending} onClick={() => act.mutate()}>
            {blocking ? 'Bloquear conta' : 'Pedir desbloqueio'}
          </Button>
        </div>
      )}
      {sent && <Alert tone="green">Pedido enviado. A conta é desbloqueada quando outro analista aprovar.</Alert>}
      <Alert>{error}</Alert>
      {a.status === 'ACTIVE' && <ManualCredit accountId={a.id} onChange={onChange} />}
    </li>
  )
}

function AuditPanel({ targets }: { targets: string[] }) {
  const trail = useQuery({
    queryKey: ['backoffice', 'audit', ...targets],
    queryFn: async () => {
      const lists = await Promise.all(targets.map((t) => api<{ events: AuditEvent[] }>('GET', `/v1/backoffice/audit?target_id=${t}&limit=50`)))
      return lists.flatMap((l) => l.events).sort((x, y) => y.seq - x.seq)
    },
  })
  const chain = useQuery({ queryKey: ['backoffice', 'audit-verify'], queryFn: () => api<{ intact: boolean; events: number; broken_at: number }>('GET', '/v1/backoffice/audit/verify') })
  return (
    <Panel title="Trilha de auditoria" icon={FileClock}
      action={chain.data && (chain.data.intact
        ? <Badge tone="green">Cadeia íntegra · {chain.data.events} eventos</Badge>
        : <Badge tone="red">Cadeia quebrada no evento {chain.data.broken_at}</Badge>)}>
      {trail.isLoading ? <Loading /> : !trail.data?.length ? <Empty icon={FileClock}>Nenhuma ação registrada.</Empty> : (
        <ol className="space-y-3">
          {trail.data.map((e) => (
            <li key={e.seq} className="flex items-start gap-3 text-sm">
              <span className="mt-0.5 w-12 shrink-0 font-mono text-xs text-subtle">#{e.seq}</span>
              <div className="min-w-0 flex-1">
                <p className="font-medium text-fg">{actionLabel(e.action)}</p>
                <p className="text-xs text-muted">
                  {e.actor_id === 'system' ? 'Sistema' : `Analista ${short(e.actor_id)}`} · {dateTimeBR(e.at)}
                  {e.details.reason ? ` · ${reasons[e.details.reason] ?? e.details.reason}` : ''}
                  {e.details.error ? ` · ${e.details.error}` : ''}
                </p>
              </div>
            </li>
          ))}
        </ol>
      )}
    </Panel>
  )
}

function CustomerPanel({ id, onDecided }: { id: string; onDecided: () => void }) {
  const qc = useQueryClient()
  const file = useQuery({ queryKey: ['backoffice', 'customer', id], queryFn: () => api<CustomerFile>('GET', `/v1/backoffice/customers/${id}`) })
  const refresh = () => qc.invalidateQueries({ queryKey: ['backoffice'] })
  if (file.isLoading) return <Panel><Loading rows={4} /></Panel>
  if (file.isError) return <Panel><Alert>{errorMessage(file.error)}</Alert></Panel>
  const f = file.data!
  const p = f.profile
  return (
    <div className="space-y-5">
      <Panel title={p?.full_name ?? 'Cliente'} icon={UserRound}
        action={p && <Badge tone={statusTone[p.kyc_status]}>{p.kyc_status === 'MANUAL_REVIEW' ? 'Em análise' : p.kyc_status === 'APPROVED' ? 'Aprovado' : p.kyc_status === 'REJECTED' ? 'Recusado' : p.kyc_status}</Badge>}>
        {p ? (
          <dl className="grid gap-4 text-sm sm:grid-cols-2">
            {([['CPF', p.cpf], ['Nascimento', p.birth_date], ['Celular', p.phone || '—'],
              ['Endereço', `${p.address.street}, ${p.address.number} · ${p.address.city}/${p.address.state}`],
              ['Analista responsável', p.reviewed_by || '—'], ['Cliente', f.customer_id]] as const).map(([k, v]) => (
              <div key={k}><dt className="text-xs text-muted">{k}</dt><dd className="font-medium break-all text-fg">{v}</dd></div>
            ))}
          </dl>
        ) : <Empty icon={UserRound}>Este cliente ainda não preencheu o cadastro.</Empty>}
      </Panel>
      {p?.kyc_status === 'MANUAL_REVIEW' && <Decision review={p} onDone={() => { refresh(); onDecided() }} />}
      <Panel title="Contas" icon={Landmark}>
        {!f.accounts.length ? <Empty icon={Landmark}>Nenhuma conta aberta.</Empty> : (
          <ul className="-my-2 divide-y divide-line">{f.accounts.map((a) => <AccountRow key={a.account.id} item={a} onChange={refresh} />)}</ul>
        )}
      </Panel>
      <AuditPanel targets={[f.customer_id, ...f.accounts.map((a) => a.account.id)]} />
    </div>
  )
}

function ApprovalItem({ item, me, onOpen }: { item: Approval; me?: string; onOpen: () => void }) {
  const qc = useQueryClient()
  const [rejecting, setRejecting] = useState(false)
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const decide = useMutation({
    mutationFn: (approve: boolean) => api<Approval>('POST', `/v1/backoffice/approvals/${item.id}/${approve ? 'approve' : 'reject'}`, { body: { reason } }),
    onSuccess: (a) => {
      setError(a.status === 'FAILED' ? `Aprovado, mas a ação falhou: ${a.failure_reason}` : '')
      qc.invalidateQueries({ queryKey: ['backoffice'] })
    },
    onError: (e) => setError(errorMessage(e)),
  })
  const mine = item.requested_by === me
  return (
    <li className="space-y-3 rounded-2xl px-3 py-3 hover:bg-surface-2">
      <div className="flex items-start gap-3">
        <IconTile icon={{ LIMIT_INCREASE: Gauge, MANUAL_CREDIT: HandCoins, UNBLOCK_ACCOUNT: LockOpen, PIX_CONTESTATION: ShieldAlert }[item.kind]} tone="credit" />
        <div className="min-w-0 flex-1">
          {item.kind === 'MANUAL_CREDIT' ? (
            <p className="text-sm font-semibold text-fg">
              Crédito de {formatBRL(centsToBRL(item.params.amount_minor))} para {item.account ? `${item.account.holder_name} · conta ${item.account.number}` : `conta ${short(item.target_id)}`}
            </p>
          ) : item.kind === 'PIX_CONTESTATION' ? (
            <>
              <p className="text-sm font-semibold text-fg">
                {item.params.decision === 'ACCEPT' ? 'Aceitar' : 'Recusar'} contestação de Pix de {formatBRL(item.contestation?.amount ?? centsToBRL(item.params.amount_minor))}
              </p>
              <p className="text-xs text-muted">
                Bloqueado {formatBRL(item.contestation?.blocked ?? centsToBRL(item.params.blocked_minor))}
                {item.contestation?.reason ? ` · ${contestationReasons[item.contestation.reason]}` : ''}
              </p>
            </>
          ) : item.kind === 'LIMIT_INCREASE' ? (
            <>
              <p className="text-sm font-semibold text-fg">
                Limite de {formatBRL(centsToBRL(item.params.granted_minor))} para {item.account?.holder_name ?? 'o cliente'}
              </p>
              <p className="text-xs text-muted">
                Hoje {formatBRL(item.current_limit)} · usado {formatBRL(item.used)}{item.score ? ` · score ${item.score}` : ''}
              </p>
            </>
          ) : (
            <p className="text-sm font-semibold text-fg">
              Desbloquear {item.account ? `${item.account.holder_name} · conta ${item.account.number}` : `conta ${short(item.target_id)}`}
            </p>
          )}
          <p className="text-xs text-muted">{item.reason} · por {mine ? 'você' : `analista ${short(item.requested_by)}`} · expira {dateTimeBR(item.expires_at)}</p>
        </div>
      </div>
      {mine ? <p className="text-xs text-subtle">Aguardando outro analista (quatro olhos).</p> : rejecting ? (
        <form className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); decide.mutate(false) }}>
          <div className="flex-1"><Field label="Motivo da recusa" value={reason} onChange={(e) => setReason(e.target.value)} /></div>
          <Button type="submit" variant="danger" size="sm" disabled={!reason.trim()} loading={decide.isPending}>Recusar</Button>
          <Button type="button" variant="ghost" size="sm" onClick={() => setRejecting(false)}>Voltar</Button>
        </form>
      ) : (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" icon={Check} loading={decide.isPending} onClick={() => decide.mutate(true)}>Aprovar</Button>
          <Button size="sm" variant="secondary" icon={X} onClick={() => setRejecting(true)}>Recusar</Button>
          {item.customer_id && <Button size="sm" variant="ghost" onClick={onOpen}>Ver cliente</Button>}
        </div>
      )}
      <Alert>{error}</Alert>
    </li>
  )
}

function ApprovalsPanel({ me, onOpenCustomer }: { me?: string; onOpenCustomer: (customerId: string) => void }) {
  const approvals = useQuery({
    queryKey: ['backoffice', 'approvals'],
    queryFn: async () => (await api<{ approvals: Approval[] }>('GET', '/v1/backoffice/approvals')).approvals,
    refetchInterval: 15_000,
  })
  const list = approvals.data ?? []
  return (
    <Panel title={`Aprovações · ${list.length}`} icon={Users}>
      {approvals.isLoading ? <Loading /> : !list.length ? <Empty icon={Users}>Nenhum pedido esperando um segundo analista.</Empty> : (
        <ul className="-mx-2 space-y-1">{list.map((a) => <ApprovalItem key={a.id} item={a} me={me} onOpen={() => a.customer_id && onOpenCustomer(a.customer_id)} />)}</ul>
      )}
    </Panel>
  )
}

type DisputeRow = Dispute & { customer_id?: string; holder_name?: string }

/** Staff steps after an accepted dispute: representment, arbitration, final decision. Each write carries a stable Idempotency-Key, so a retry never moves money twice. */
function DisputeCaseActions({ item }: { item: DisputeRow }) {
  const qc = useQueryClient()
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const [idem, setIdem] = useState(newIdempotencyKey)
  const step = useMutation({
    mutationFn: ({ path, body }: { path: string; body: Record<string, unknown> }) => api('POST', `/v1/backoffice/disputes/${item.id}/${path}`, { body, idempotent: idem }),
    onSuccess: () => { setReason(''); setError(''); setIdem(newIdempotencyKey()); qc.invalidateQueries({ queryKey: ['backoffice'] }) },
    onError: (e) => setError(errorMessage(e)),
  })
  const stage = item.case_stage
  const run = (path: string, body: Record<string, unknown>) => step.mutate({ path, body: { reason, ...body } })
  return (
    <div className="space-y-2">
      <Field label={stage === 'ARBITRATION' ? 'Motivo da decisão final' : 'Motivo (obrigatório)'} value={reason} onChange={(e) => { setReason(e.target.value); setIdem(newIdempotencyKey()) }} />
      <div className="flex flex-wrap gap-2">
        {stage === 'CHARGEBACK_DECIDED' && <Button size="sm" variant="secondary" disabled={!reason.trim()} loading={step.isPending} onClick={() => run('representment', {})}>Registrar reapresentação</Button>}
        {stage === 'REPRESENTMENT' && <Button size="sm" variant="secondary" disabled={!reason.trim()} loading={step.isPending} onClick={() => run('arbitration', {})}>Levar à arbitragem</Button>}
        {stage === 'ARBITRATION' && <>
          <Button size="sm" icon={Check} disabled={!reason.trim()} loading={step.isPending} onClick={() => run('arbitration/decide', { won: true })}>Decidir a favor do cliente</Button>
          <Button size="sm" variant="danger" icon={X} disabled={!reason.trim()} loading={step.isPending} onClick={() => run('arbitration/decide', { won: false })}>Decidir contra (banco absorve)</Button>
        </>}
      </div>
      {stage === 'ARBITRATION' && <p className="text-xs text-muted">A decisão final precisa de um analista diferente de quem aceitou, reapresentou ou levou o caso à arbitragem. O estorno do cliente é mantido; se perdermos, o prejuízo vai para a conta do banco, uma única vez.</p>}
      <Alert>{error}</Alert>
    </div>
  )
}

export function DisputeItem({ item, onOpen }: { item: DisputeRow; onOpen: () => void }) {
  const qc = useQueryClient()
  const [rejecting, setRejecting] = useState(false)
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const decide = useMutation({
    mutationFn: (won: boolean) => api('POST', `/v1/backoffice/disputes/${item.id}/decide`, { body: { won, reason } }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['backoffice'] }),
    onError: (e) => setError(errorMessage(e)),
  })
  const progress = disputeProgress(item)
  return (
    <li className="space-y-3 rounded-2xl px-3 py-3 hover:bg-surface-2">
      <div className="flex items-start gap-3">
        <IconTile icon={CreditCard} tone={item.reason === 'NOT_RECOGNIZED' ? 'red' : 'amber'} />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-semibold text-fg">{item.merchant_name} · {formatBRL(item.amount)} {item.status !== 'OPEN' && <Badge tone={progress.tone}>{progress.label}</Badge>}</p>
          <p className="text-xs text-muted">{disputeReasons[item.reason]}{item.holder_name ? ` · ${item.holder_name}` : ''} · compra em {dateTimeBR(item.purchased_at)}</p>
          {item.description && <p className="mt-1 text-xs text-fg-2">“{item.description}”</p>}
          {item.representment_reason && <p className="mt-1 text-xs text-fg-2">Reapresentação ({item.representment_by}): {item.representment_reason}</p>}
        </div>
      </div>
      {item.status === 'WON' && item.case_stage && item.case_stage !== 'FINAL' ? (
        <>
          <DisputeCaseActions item={item} />
          {item.customer_id && <Button size="sm" variant="ghost" onClick={onOpen}>Ver cliente</Button>}
        </>
      ) : item.status !== 'OPEN' ? (
        item.customer_id ? <Button size="sm" variant="ghost" onClick={onOpen}>Ver cliente</Button> : null
      ) : rejecting ? (
        <form className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); decide.mutate(false) }}>
          <div className="flex-1"><Field label="Motivo da recusa" value={reason} onChange={(e) => setReason(e.target.value)} /></div>
          <Button type="submit" variant="danger" size="sm" disabled={!reason.trim()} loading={decide.isPending}>Recusar</Button>
          <Button type="button" variant="ghost" size="sm" onClick={() => setRejecting(false)}>Voltar</Button>
        </form>
      ) : (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" icon={Check} loading={decide.isPending} onClick={() => decide.mutate(true)}>Aceitar e estornar</Button>
          <Button size="sm" variant="secondary" icon={X} onClick={() => setRejecting(true)}>Recusar</Button>
          {item.customer_id && <Button size="sm" variant="ghost" onClick={onOpen}>Ver cliente</Button>}
        </div>
      )}
      <Alert>{error}</Alert>
    </li>
  )
}

function LimitItem({ item, waiting, onOpen }: { item: LimitRequest; waiting: boolean; onOpen: () => void }) {
  const qc = useQueryClient()
  const [mode, setMode] = useState<'idle' | 'approve' | 'reject'>('idle')
  const [granted, setGranted] = useState<string | null>(null)
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const decide = useMutation({
    mutationFn: (approve: boolean) => api('POST', `/v1/backoffice/limit-requests/${item.id}/decide`, { body: { approve, granted: approve ? granted ?? '' : '', reason } }),
    onSuccess: () => { setMode('idle'); setError(''); qc.invalidateQueries({ queryKey: ['backoffice'] }) },
    onError: (e) => setError(errorMessage(e)),
  })
  const effective = Number(granted ?? item.requested.amount)
  const fourEyes = mode === 'approve' && effective > FOUR_EYES_LIMIT
  return (
    <li className="space-y-3 rounded-2xl px-3 py-3 hover:bg-surface-2">
      <div className="flex items-start gap-3">
        <IconTile icon={Gauge} tone="credit" />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-semibold text-fg">{item.holder_name ?? 'Cliente'} · {formatBRL(item.current_limit)} → {formatBRL(item.requested)}</p>
          <p className="text-xs text-muted">Usado {formatBRL(item.used)}{item.score ? ` · score ${item.score}` : ''} · pedido em {dateTimeBR(item.created_at)}</p>
        </div>
      </div>
      {waiting && <p className="text-xs text-subtle">Aprovação enviada: aguardando um segundo analista (quatro olhos).</p>}
      {mode === 'idle' && !waiting && (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" icon={Check} onClick={() => setMode('approve')}>Aprovar</Button>
          <Button size="sm" variant="secondary" icon={X} onClick={() => setMode('reject')}>Recusar</Button>
          {item.customer_id && <Button size="sm" variant="ghost" onClick={onOpen}>Ver cliente</Button>}
        </div>
      )}
      {mode !== 'idle' && (
        <form className="space-y-2" onSubmit={(e) => { e.preventDefault(); decide.mutate(mode === 'approve') }}>
          {mode === 'approve' && <MoneyField label="Limite concedido" optional hint={`Em branco: ${formatBRL(item.requested)}`} onValue={setGranted} />}
          {fourEyes && <Alert tone="amber">Acima de {formatBRL(String(FOUR_EYES_LIMIT))}: um segundo analista precisa confirmar.</Alert>}
          <Field label={mode === 'reject' ? 'Motivo da recusa' : fourEyes ? 'Justificativa para o segundo analista' : 'Observação (opcional)'}
            value={reason} onChange={(e) => setReason(e.target.value)} />
          <div className="flex gap-2">
            <Button type="submit" size="sm" variant={mode === 'approve' ? 'primary' : 'danger'} disabled={(mode === 'reject' || fourEyes) && !reason.trim()} loading={decide.isPending}>
              {mode === 'reject' ? 'Recusar' : fourEyes ? 'Enviar para segundo analista' : 'Confirmar aprovação'}
            </Button>
            <Button type="button" size="sm" variant="ghost" onClick={() => setMode('idle')}>Voltar</Button>
          </div>
        </form>
      )}
      <Alert>{error}</Alert>
    </li>
  )
}

function LimitsPanel({ onOpenCustomer }: { onOpenCustomer: (customerId: string) => void }) {
  const requests = useQuery({
    queryKey: ['backoffice', 'limits'],
    queryFn: async () => (await api<{ requests: LimitRequest[] }>('GET', '/v1/backoffice/limit-requests')).requests,
    refetchInterval: 15_000,
  })
  const approvals = useQuery({
    queryKey: ['backoffice', 'approvals'],
    queryFn: async () => (await api<{ approvals: Approval[] }>('GET', '/v1/backoffice/approvals')).approvals,
    refetchInterval: 15_000,
  })
  const waiting = new Set((approvals.data ?? []).filter((a) => a.kind === 'LIMIT_INCREASE').map((a) => a.target_id))
  const list = requests.data ?? []
  return (
    <Panel title={`Limites · ${list.length}`} icon={Gauge}>
      {requests.isLoading ? <Loading /> : !list.length ? <Empty icon={Gauge}>Nenhum pedido de limite esperando análise.</Empty> : (
        <ul className="-mx-2 space-y-1">{list.map((r) => <LimitItem key={r.id} item={r} waiting={waiting.has(r.id)} onOpen={() => r.customer_id && onOpenCustomer(r.customer_id)} />)}</ul>
      )}
    </Panel>
  )
}

function DisputesPanel({ onOpenCustomer }: { onOpenCustomer: (customerId: string) => void }) {
  const [showAccepted, setShowAccepted] = useState(false)
  const get = async (q: string) => (await api<{ disputes: DisputeRow[] }>('GET', `/v1/backoffice/disputes?${q}`)).disputes
  // Waiting for an analyst: open ones, and accepted ones the merchant re-presented or that went to arbitration.
  const disputes = useQuery({
    queryKey: ['backoffice', 'disputes'],
    queryFn: async () => {
      // One failing list must not blank the others: show what loaded and flag the rest.
      const parts = await Promise.allSettled(['status=OPEN', 'stage=REPRESENTMENT', 'stage=ARBITRATION'].map(get))
      const ok = parts.flatMap((p) => (p.status === 'fulfilled' ? [p.value] : []))
      if (!ok.length) throw (parts[0] as PromiseRejectedResult).reason
      return { rows: ok.flat(), partial: ok.length < parts.length }
    },
    refetchInterval: 15_000,
  })
  // Accepted and not re-presented (yet): only fetched when asked for, they stay there for good.
  const accepted = useQuery({ queryKey: ['backoffice', 'disputes', 'accepted'], queryFn: () => get('stage=CHARGEBACK_DECIDED'), enabled: showAccepted })
  const list = disputes.data?.rows ?? []
  return (
    <Panel title={`Contestações · ${list.length}`} icon={CreditCard}>
      {disputes.data?.partial && <p className="text-xs text-danger" role="alert">Parte da lista não carregou; tentando de novo em instantes.</p>}
      {disputes.isLoading ? <Loading /> : !list.length ? <Empty icon={CreditCard}>Nenhuma compra contestada esperando análise.</Empty> : (
        <ul className="-mx-2 space-y-1">{list.map((d) => <DisputeItem key={d.id} item={d} onOpen={() => d.customer_id && onOpenCustomer(d.customer_id)} />)}</ul>
      )}
      <Button size="sm" variant="ghost" onClick={() => setShowAccepted((v) => !v)}>{showAccepted ? 'Esconder aceitas' : 'Ver aceitas (reapresentação)'}</Button>
      {showAccepted && (accepted.isLoading ? <Loading /> : !(accepted.data ?? []).length ? <Empty icon={CreditCard}>Nenhuma contestação aceita sem reapresentação.</Empty> : (
        <ul className="-mx-2 space-y-1">{(accepted.data ?? []).map((d) => <DisputeItem key={d.id} item={d} onOpen={() => d.customer_id && onOpenCustomer(d.customer_id)} />)}</ul>
      ))}
    </Panel>
  )
}

function PixContestationItem({ item }: { item: PixContestation }) {
  const qc = useQueryClient()
  const [mode, setMode] = useState<'idle' | 'accept' | 'reject'>('idle')
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const [info, setInfo] = useState('')
  const decide = useMutation({
    mutationFn: (accept: boolean) => api<{ status?: string }>('POST', `/v1/backoffice/pix-contestations/${item.id}/decide`, { body: { accept, reason } }),
    onSuccess: (_r, accept) => {
      setMode('idle'); setReason(''); setError('')
      setInfo(item.needs_second_analyst ? 'Pedido enviado: outro analista precisa aprovar (quatro olhos).' : accept ? 'Contestação aceita.' : 'Contestação recusada.')
      qc.invalidateQueries({ queryKey: ['backoffice'] })
    },
    onError: (e) => setError(errorMessage(e)),
  })
  return (
    <li className="space-y-3 rounded-2xl px-3 py-3 hover:bg-surface-2">
      <div className="flex items-start gap-3">
        <IconTile icon={ShieldAlert} tone="red" />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-semibold text-fg">{formatBRL(item.amount)} · bloqueado {formatBRL(item.blocked)}</p>
          <p className="text-xs text-muted">{item.reason ? contestationReasons[item.reason] : ''} · aberta em {dateTimeBR(item.created_at)}{item.analysis_deadline_at ? ` · prazo ${dateTimeBR(item.analysis_deadline_at)}` : ''}</p>
          {item.unrecoverable && item.unrecoverable.amount !== '0.00' && <p className="text-xs text-muted">{formatBRL(item.unrecoverable)} sem como recuperar.</p>}
          {item.description && <p className="mt-1 text-xs text-fg-2">“{item.description}”</p>}
          {item.needs_second_analyst && <p className="mt-1 text-xs text-warning">Acima de R$ 10.000,00: precisa da aprovação de um segundo analista.</p>}
        </div>
      </div>
      {mode !== 'idle' ? (
        <form className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); decide.mutate(mode === 'accept') }}>
          <div className="flex-1"><Field label={mode === 'accept' ? 'Motivo da devolução' : 'Motivo da recusa'} maxLength={contestationTextMax} value={reason} onChange={(e) => setReason(e.target.value)} /></div>
          <Button type="submit" variant={mode === 'accept' ? 'primary' : 'danger'} size="sm" disabled={!reason.trim()} loading={decide.isPending}>{mode === 'accept' ? 'Devolver' : 'Recusar'}</Button>
          <Button type="button" variant="ghost" size="sm" onClick={() => setMode('idle')}>Voltar</Button>
        </form>
      ) : (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" icon={Check} onClick={() => { setMode('accept'); setInfo('') }}>Aceitar e devolver</Button>
          <Button size="sm" variant="secondary" icon={X} onClick={() => { setMode('reject'); setInfo('') }}>Recusar</Button>
        </div>
      )}
      <Alert tone="green">{info}</Alert>
      <Alert>{error}</Alert>
    </li>
  )
}

function PixContestationsPanel() {
  const queue = useQuery({
    queryKey: ['backoffice', 'pix-contestations'],
    queryFn: async () => (await api<{ contestations: PixContestation[] }>('GET', '/v1/backoffice/pix-contestations')).contestations,
    refetchInterval: 15_000,
  })
  const list = queue.data ?? []
  return (
    <Panel title={`Contestações de Pix · ${list.length}`} icon={ShieldAlert}>
      {queue.isLoading ? <Loading /> : !list.length ? <Empty icon={ShieldAlert}>Nenhum Pix contestado esperando análise.</Empty> : (
        <ul className="-mx-2 space-y-1">{list.map((c) => <PixContestationItem key={c.id} item={c} />)}</ul>
      )}
    </Panel>
  )
}

/** The back office needs a second factor; a password-only analyst enrolls here first. */
function MFAGate() {
  const [enabled, setEnabled] = useState(false)
  return (
    <main className="mx-auto max-w-lg space-y-5 px-4 py-12">
      <div>
        <h1 className="text-[34px] font-bold tracking-[-0.02em] text-fg">Proteja seu acesso</h1>
        <p className="text-sm text-muted">O back office exige verificação em duas etapas. Configure o autenticador e entre de novo.</p>
      </div>
      <TOTP onEnabled={() => setEnabled(true)} />
      {enabled && <Button icon={ShieldCheck} onClick={() => logout()}>Entrar de novo</Button>}
    </main>
  )
}

export function BackofficePage() {
  const me = useMe()
  const [selected, setSelected] = useState<string | null>(null)
  const [search, setSearch] = useState('')
  const mfa = me.data?.mfa !== false
  const queue = useQuery({
    queryKey: ['backoffice', 'reviews'],
    queryFn: async () => (await api<{ reviews: Review[] }>('GET', '/v1/backoffice/kyc/reviews')).reviews,
    refetchInterval: 15_000,
    enabled: mfa,
  })
  const scope = useReveal<HTMLElement>([])
  const list = queue.data ?? []
  return (
    <div className="min-h-full">
      <header className="bar safe-top sticky top-0 z-30 flex items-center justify-between gap-3 border-b px-5 pb-3 sm:px-8">
        <div className="flex items-center gap-3"><Brand /><Badge tone="credit">Back office</Badge></div>
        <div className="flex items-center gap-2">
          <ThemeSwitch compact />
          <Button variant="ghost" size="sm" icon={LogOut} onClick={() => logout()}>Sair</Button>
        </div>
      </header>
      {!mfa ? <MFAGate /> : <main ref={scope} className="mx-auto grid max-w-7xl gap-6 px-4 py-8 sm:px-8 lg:grid-cols-[380px_1fr]">
        <div className="space-y-5">
          <div data-reveal>
            <h1 className="text-[34px] font-bold tracking-[-0.02em] text-fg">Análises</h1>
            <p className="text-sm text-muted">Cadastros que o bureau mandou para revisão manual. Analista {me.data?.customer_id.slice(0, 8)}.</p>
          </div>
          <form data-reveal className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); if (search.trim()) setSelected(search.trim()) }}>
            <div className="flex-1"><Field label="Buscar cliente pelo id" value={search} onChange={(e) => setSearch(e.target.value)} placeholder="id do cliente" /></div>
            <Button type="submit" variant="secondary" icon={Search}>Abrir</Button>
          </form>
          <Panel title={`Análises pendentes · ${list.length}`} icon={Inbox}>
            {queue.isLoading ? <Loading /> : !list.length ? <Empty icon={Inbox}>Nenhum cadastro esperando análise.</Empty> : (
              <ul className="-mx-2 space-y-1">
                {list.map((r) => (
                  <li key={r.customer_id}>
                    <button onClick={() => setSelected(r.customer_id)}
                      className={cx('flex w-full items-center gap-3 rounded-2xl px-3 py-3 text-left transition',
                        selected === r.customer_id ? 'glass-strong' : 'hover:bg-surface-2')}>
                      <IconTile icon={ShieldAlert} tone="amber" />
                      <div className="min-w-0 flex-1">
                        <p className="truncate text-sm font-semibold text-fg">{r.full_name}</p>
                        <p className="text-xs text-muted">{r.cpf} · {reasons[r.kyc_reason] ?? r.kyc_reason}</p>
                      </div>
                      <span className="text-xs text-subtle">{dateTimeBR(r.updated_at)}</span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </Panel>
          <ApprovalsPanel me={me.data?.customer_id} onOpenCustomer={setSelected} />
          <DisputesPanel onOpenCustomer={setSelected} />
          <PixContestationsPanel />
          <LimitsPanel onOpenCustomer={setSelected} />
        </div>
        <div>
          {selected ? <CustomerPanel key={selected} id={selected} onDecided={() => setSelected(selected)} /> : (
            <Panel><Empty icon={UserRound}>Escolha um cadastro na fila ou busque um cliente.</Empty></Panel>
          )}
        </div>
      </main>}
    </div>
  )
}
