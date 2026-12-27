import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useAccount } from '../app/queries'
import { MoneyField } from '../components/MoneyField'
import { MoneyActionConfirmation } from '../components/MoneyActionConfirmation'
import { useStepUp } from '../components/StepUp'
import { Eye, EyeOff, Globe, Lock, LockOpen, Nfc, Pause, Play, Plus, Receipt, ShieldAlert, ShoppingCart, Smartphone, Timer, Trash2, Wifi } from 'lucide-react'
import { BankCard } from '../components/BankCard'
import { Alert, Badge, Button, Empty, Field, IconButton, IconTile, Loading, Modal, PageTitle, Panel, Sandbox, Select, Toggle } from '../components/ui'
import { cx, dateTimeBR } from '../lib/format'
import { api } from '../lib/api'
import { createSubmissionKey } from '../lib/idempotency'
import { withMinDuration } from '../lib/actionTiming'
import { declineReasonText, disputeProgress, disputeReasons, errorMessage, formatBRL, parseBRL, type Card, type CardControlsPatch, type CardDetails, type CardPurchase, type CardSecurityControls, type CardToken, type DisputeReason } from '@bank/core'
import { normalizeMonthlyLimitCents, resolveCardSecurityControls, updateCardControls } from '../lib/cards'

const wallets: Record<string, string> = { APPLE_PAY: 'Apple Pay', GOOGLE_PAY: 'Google Pay', SAMSUNG_PAY: 'Samsung Pay', MERCHANT: 'Loja' }

function centsToDecimal(cents: number): string {
  const abs = Math.abs(cents)
  const units = Math.floor(abs / 100)
  const rem = String(abs % 100).padStart(2, '0')
  return `${cents < 0 ? '-' : ''}${units}.${rem}`
}

/** Security controls and monthly spend limit for a card, backed by PATCH /v1/cards/{id}/controls. */
export function CardSecurityControlsPanel({ card, onChange, compromised, spent = false }: { card: Card; onChange: () => void; compromised: boolean; spent?: boolean }) {
  const baseControls = resolveCardSecurityControls(card)
  const [override, setOverride] = useState<{ cardRef: Card; controls: CardSecurityControls } | null>(null)
  const controls = override && override.cardRef === card ? override.controls : baseControls
  const [limitInput, setLimitInput] = useState(
    baseControls.monthly_spend_limit_cents !== null ? centsToDecimal(baseControls.monthly_spend_limit_cents).replace('.', ',') : '',
  )
  const [statusMessage, setStatusMessage] = useState('')
  const [error, setError] = useState('')

  const mutation = useMutation({
    mutationFn: (patch: CardControlsPatch) => updateCardControls(card.id, patch),
    onSuccess: (updated, patch) => {
      setError('')
      setOverride((prev) => {
        const current = prev && prev.cardRef === card ? prev.controls : baseControls
        const merged = {
          ...current,
          ...patch,
          ...(updated ?? {}),
        }
        return {
          cardRef: card,
          controls: {
            ...merged,
            monthly_spend_limit_cents: normalizeMonthlyLimitCents(merged.monthly_spend_limit_cents),
          },
        }
      })
      if (patch.monthly_spend_limit_cents === 0) setLimitInput('')
      setStatusMessage('Controles salvos.')
      onChange()
    },
    onError: (e) => {
      setOverride(null)
      setStatusMessage('')
      setError(errorMessage(e))
    },
    onMutate: (patch) => {
      setError('')
      setStatusMessage('Salvando...')
      const next = { ...controls, ...patch }
      setOverride({
        cardRef: card,
        controls: {
          ...next,
          monthly_spend_limit_cents: normalizeMonthlyLimitCents(next.monthly_spend_limit_cents),
        },
      })
    },
  })

  const disabled = card.status === 'CANCELLED'
  const ml = card.monthly_limit
  const pct = ml ? Math.min(100, (Number(ml.used.amount) / Number(ml.amount.amount)) * 100) : 0
  const parsedLimit = limitInput.trim() === '' ? null : parseBRL(limitInput)
  const invalidLimit = limitInput.trim() !== '' && parsedLimit === null

  const toggle = (key: 'frozen' | 'allow_online' | 'allow_international' | 'allow_contactless') => (next: boolean) => {
    mutation.mutate({ [key]: next })
  }

  const handleSaveLimit = (e: React.FormEvent) => {
    e.preventDefault()
    if (invalidLimit || parsedLimit === null) return
    const cents = Number(parsedLimit.replace('.', ''))
    mutation.mutate({ monthly_spend_limit_cents: cents })
  }

  return (
    <Panel title="Controles de Segurança" icon={Lock}>
      <div className="-my-2 divide-y divide-line">
        <Toggle
          label="Congelar Cartão"
          description="Bloqueia temporariamente novas compras no cartão"
          checked={controls.frozen}
          disabled={disabled || compromised || spent || mutation.isPending}
          onChange={toggle('frozen')}
        />
        <Toggle
          label="Compras Online"
          description="Sites e aplicativos"
          checked={controls.allow_online}
          disabled={disabled || mutation.isPending}
          onChange={toggle('allow_online')}
        />
        <Toggle
          label="Compras Internacionais"
          description="Fora do Brasil"
          checked={controls.allow_international}
          disabled={disabled || mutation.isPending}
          onChange={toggle('allow_international')}
        />
        <Toggle
          label="Contactless"
          description="Pagamento por aproximação na maquininha"
          checked={controls.allow_contactless}
          disabled={disabled || mutation.isPending}
          onChange={toggle('allow_contactless')}
        />

        <div className="space-y-3 py-4">
          <div className="flex items-center justify-between gap-2">
            <p className="text-sm font-medium text-fg">Limite Mensal</p>
            {controls.monthly_spend_limit_cents !== null && (
              <span className="text-xs font-semibold tabular-nums text-fg-2">
                {formatBRL(centsToDecimal(controls.monthly_spend_limit_cents))}
              </span>
            )}
          </div>

          {ml && (
            <>
              <div
                className="h-1.5 overflow-hidden rounded-full bg-surface-2"
                role="meter"
                aria-label="Limite mensal do cartão"
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={Math.round(pct)}
              >
                <div className={cx('h-full rounded-full', pct >= 100 ? 'bg-danger' : pct >= 80 ? 'bg-warning' : 'bg-positive')} style={{ width: `${pct}%` }} />
              </div>
              <p className="text-xs text-muted">
                <span className="tabular font-semibold text-fg">{formatBRL(ml.used)}</span> de {formatBRL(ml.amount)} usados este mês. Acima disso, as compras são recusadas.
              </p>
            </>
          )}

          {controls.monthly_spend_limit_cents === null && !ml && (
            <p className="text-xs text-muted">Sem limite próprio: vale o saldo da conta (débito) ou o limite do crédito.</p>
          )}

          {!disabled && (
            <form className="space-y-2.5" onSubmit={handleSaveLimit}>
              <Field
                label="Limite Mensal (R$)"
                inputMode="decimal"
                placeholder="0,00"
                value={limitInput}
                disabled={mutation.isPending}
                error={invalidLimit ? 'Valor inválido' : undefined}
                hint="Deixe um valor positivo em reais (ex: 1.500,00)."
                onChange={(e) => setLimitInput(e.target.value)}
              />
              <div className="flex flex-wrap gap-2">
                <Button type="submit" size="sm" disabled={!parsedLimit || invalidLimit} loading={mutation.isPending}>
                  Salvar limite
                </Button>
                {controls.monthly_spend_limit_cents !== null && (
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    loading={mutation.isPending}
                    onClick={() => {
                      mutation.mutate({ monthly_spend_limit_cents: 0 })
                    }}
                  >
                    Remover limite
                  </Button>
                )}
              </div>
            </form>
          )}
        </div>
      </div>

      {statusMessage && (
        <p role="status" aria-live="polite" className="mt-3 text-xs font-medium text-positive">
          {statusMessage}
        </p>
      )}
      <Alert>{error}</Alert>
    </Panel>
  )
}

function Wallets({ accountId, card, confirm }: { accountId: string; card: Card; confirm: () => Promise<string> }) {
  const qc = useQueryClient()
  const base = `/v1/accounts/${accountId}/cards/${card.id}/tokens`
  const [open, setOpen] = useState(false)
  const [wallet, setWallet] = useState('APPLE_PAY')
  const [device, setDevice] = useState('')
  const [created, setCreated] = useState<CardToken | null>(null)
  const [error, setError] = useState('')
  const tokens = useQuery({ queryKey: ['cards', card.id, 'tokens'], queryFn: async () => (await api<{ tokens: CardToken[] }>('GET', base)).tokens })
  const refresh = () => qc.invalidateQueries({ queryKey: ['cards', card.id, 'tokens'] })
  const add = useMutation({
    mutationFn: async () => api<CardToken>('POST', base, { body: { wallet, device_name: device }, stepUp: await confirm() }),
    onSuccess: (t) => { setCreated(t); refresh() },
    onError: (e) => setError(e instanceof Error && e.message === 'cancelled' ? '' : errorMessage(e)),
  })
  const act = useMutation({
    mutationFn: async ({ t, action }: { t: CardToken; action: 'suspend' | 'resume' | 'delete' }) =>
      action === 'delete' ? api('DELETE', `${base}/${t.id}`)
        : api('POST', `${base}/${t.id}/${action}`, action === 'resume' ? { stepUp: await confirm() } : {}),
    onSuccess: refresh,
  })
  return (
    <Panel title="Carteiras digitais" icon={Smartphone} action={<Button variant="ghost" size="sm" icon={Plus} onClick={() => { setOpen(true); setCreated(null); setError('') }}>Adicionar</Button>}>
      {!tokens.data?.length ? <Empty icon={Smartphone}>Use o cartão no celular sem mostrar o número dele.</Empty> : (
        <ul className="-my-1 divide-y divide-line">
          {tokens.data.map((t) => (
            <li key={t.id} className="flex items-center gap-2 py-3">
              <IconTile icon={Smartphone} tone={t.status === 'ACTIVE' ? 'brand' : 'amber'} />
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-semibold text-fg">{wallets[t.wallet] ?? t.wallet} · {t.device_name}</p>
                <p className="text-xs text-muted">Token final {t.last4}</p>
              </div>
              <Badge tone={t.status === 'ACTIVE' ? 'green' : 'amber'}>{t.status === 'ACTIVE' ? 'Ativo' : 'Suspenso'}</Badge>
              <IconButton icon={t.status === 'ACTIVE' ? Pause : Play} label={t.status === 'ACTIVE' ? 'Suspender' : 'Reativar'}
                onClick={() => act.mutate({ t, action: t.status === 'ACTIVE' ? 'suspend' : 'resume' })} />
              <IconButton icon={Trash2} label="Remover" className="hover:text-danger" onClick={() => act.mutate({ t, action: 'delete' })} />
            </li>
          ))}
        </ul>
      )}
      <Modal open={open} onClose={() => setOpen(false)} title="Adicionar à carteira">
        {created ? (
          <div className="space-y-3 text-sm">
            <Alert tone="green">Cartão adicionado ao {wallets[created.wallet]}.</Alert>
            <p className="text-fg-2">Número do token (só a carteira recebe; mostrado aqui por ser o ambiente de testes):</p>
            <p className="font-mono text-base">{created.token_pan}</p>
          </div>
        ) : (
          <form onSubmit={(e) => { e.preventDefault(); add.mutate() }} className="space-y-4">
            <Select label="Carteira" value={wallet} onChange={(e) => setWallet(e.target.value)}>
              {Object.entries(wallets).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
            </Select>
            <Field label="Aparelho" required placeholder="iPhone da Ana" value={device} onChange={(e) => setDevice(e.target.value)} />
            <Alert>{error}</Alert>
            <Button type="submit" loading={add.isPending}>Adicionar</Button>
          </form>
        )}
      </Modal>
    </Panel>
  )
}

function SimulatePurchase({ card, reveal }: { card: Card; reveal: () => Promise<CardDetails> }) {
  const qc = useQueryClient()
  const [amount, setAmount] = useState<string | null>(null)
  const [merchant, setMerchant] = useState('PADARIA SAO JOSE')
  const [fn, setFn] = useState('DEBIT')
  const [installments, setInstallments] = useState('1')
  const [country, setCountry] = useState('BR')
  const [result, setResult] = useState('')
  const [confirming, setConfirming] = useState(false)
  const submissionKey = useRef(createSubmissionKey()).current
  const buy = useMutation({
    mutationFn: async (idempotent: string) => {
      const d = await reveal()
      return withMinDuration((async () => {
        const auth = await api<{ id: string; status: string; response_code: string; reason: string }>('POST', '/v1/sandbox/card-network/authorizations', {
          body: { pan: d.pan, expiry_month: d.expiry_month, expiry_year: d.expiry_year, cvv: d.cvv, amount, merchant_name: merchant, mcc: '5462', country, channel: 'ONLINE', function: fn, installments: fn === 'CREDIT' ? Number(installments) : 1, network_reference: idempotent }, idempotent })
        if (auth.status === 'APPROVED') await api('POST', `/v1/sandbox/card-network/authorizations/${auth.id}/clear`, { body: {} })
        return auth
      })())
    },
    onSuccess: (a) => {
      submissionKey.reset()
      setResult(a.status === 'APPROVED' ? `Aprovada: ${formatBRL(amount!)} em ${merchant}.` : `Recusada (código ${a.response_code}): ${declineReasonText(a.reason)}.`)
      qc.invalidateQueries({ queryKey: ['balance'] })
      qc.invalidateQueries({ queryKey: ['purchases', card.id] })
    },
    onError: (e) => setResult(e instanceof Error && e.message === 'cancelled' ? '' : errorMessage(e)),
  })
  // A temporary card is cancelled by its purchase: keep the outcome on screen.
  if (card.status !== 'ACTIVE' && !result) return null
  return (
    <Sandbox>
      <form onSubmit={(e) => { e.preventDefault(); setResult(''); setConfirming(true) }} className="grid gap-3 sm:grid-cols-2">
        <MoneyField label="Simular compra de" onValue={setAmount} />
        <Field label="Loja" value={merchant} onChange={(e) => setMerchant(e.target.value.toUpperCase())} />
        <Select label="Função" value={fn} onChange={(e) => setFn(e.target.value)}><option value="DEBIT">Débito</option><option value="CREDIT">Crédito</option></Select>
        <Select label="País" value={country} onChange={(e) => setCountry(e.target.value)}><option value="BR">Brasil</option><option value="US">Estados Unidos</option></Select>
        {fn === 'CREDIT' && (
          <Select label="Parcelas" value={installments} onChange={(e) => setInstallments(e.target.value)}>
            {Array.from({ length: 12 }, (_, i) => i + 1).map((n) => <option key={n} value={n}>{n === 1 ? 'À vista' : `${n}x sem juros`}</option>)}
          </Select>
        )}
        <div className="sm:col-span-2"><Button type="submit" icon={ShoppingCart} disabled={!amount}>Passar o cartão</Button></div>
      </form>
      {result && <p className="mt-3 text-sm font-medium text-warning">{result}</p>}
      <MoneyActionConfirmation
        open={confirming}
        title="Confirmar compra no cartão"
        details={[
          { label: 'Tipo', value: fn === 'DEBIT' ? 'Compra no débito' : 'Compra no crédito' },
          { label: 'Valor', value: amount ? formatBRL(amount) : '—' },
          { label: 'Destino', value: merchant },
          { label: 'Parcelas', value: fn === 'CREDIT' ? `${installments}x` : 'À vista' },
        ]}
        pending={buy.isPending}
        error={buy.isError ? result : undefined}
        onCancel={() => setConfirming(false)}
        onConfirm={async () => { setResult(''); await buy.mutateAsync(submissionKey.forSubmission(JSON.stringify([card.id, amount, merchant, fn, installments, country]))) }}
      />
    </Sandbox>
  )
}

function DisputeForm({ base, purchase, onDone }: { base: string; purchase: CardPurchase; onDone: () => void }) {
  const [reason, setReason] = useState<DisputeReason>('NOT_RECEIVED')
  const [amount, setAmount] = useState<string | null>(null)
  const [description, setDescription] = useState('')
  const [error, setError] = useState('')
  const open = useMutation({
    mutationFn: () => api('POST', `${base}/purchases/${purchase.id}/disputes`, { body: { reason, amount: amount ?? '', description } }),
    onSuccess: onDone,
    onError: (e) => setError(errorMessage(e)),
  })
  return (
    <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); open.mutate() }}>
      <p className="text-sm text-fg-2">{purchase.merchant_name} · {formatBRL(purchase.cleared_amount)} · {dateTimeBR(purchase.created_at)}</p>
      <Select label="O que aconteceu?" value={reason} onChange={(e) => setReason(e.target.value as DisputeReason)}>
        {Object.entries(disputeReasons).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
      </Select>
      {reason === 'NOT_RECOGNIZED'
        ? <Alert tone="amber">Por segurança, o cartão será bloqueado assim que você enviar. Depois é só pedir um novo.</Alert>
        : <MoneyField label="Valor contestado" optional hint={`Até ${formatBRL(purchase.cleared_amount)}; em branco, a compra toda.`} onValue={setAmount} />}
      <Field label="Conte o que houve (opcional)" value={description} maxLength={500} onChange={(e) => setDescription(e.target.value)} />
      <Alert>{error}</Alert>
      <Button type="submit" icon={ShieldAlert} loading={open.isPending}>Enviar contestação</Button>
    </form>
  )
}

function Purchases({ accountId, card }: { accountId: string; card: Card }) {
  const qc = useQueryClient()
  const base = `/v1/accounts/${accountId}/cards/${card.id}`
  const [disputing, setDisputing] = useState<CardPurchase | null>(null)
  const purchases = useQuery({
    queryKey: ['purchases', card.id],
    queryFn: async () => (await api<{ purchases: CardPurchase[] }>('GET', `${base}/purchases`)).purchases,
  })
  const list = (purchases.data ?? []).filter((p) => p.status === 'CLEARED' || p.status === 'APPROVED')
  return (
    <Panel title="Compras" icon={Receipt}>
      {purchases.isLoading ? <Loading /> : !list.length ? <Empty icon={Receipt}>As compras com este cartão aparecem aqui.</Empty> : (
        <ul className="-my-2 divide-y divide-line">
          {list.map((p) => {
            const refunded = Number(p.refunded_amount.amount) > 0
            const d = p.dispute
            return (
              <li key={p.id} className="flex items-center gap-3 py-3">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-semibold text-fg">{p.merchant_name}</p>
                  <p className="text-xs text-muted">
                    {p.function === 'CREDIT' ? 'Crédito' : 'Débito'}{(p.installments ?? 1) > 1 && ` em ${p.installments}x`} · {dateTimeBR(p.created_at)}
                    {refunded && ` · estornado ${formatBRL(p.refunded_amount)}`}
                  </p>
                  {d?.case_stage && d.case_stage !== 'CHARGEBACK_DECIDED' && <p className="mt-0.5 text-xs text-fg-2">{disputeProgress(d).note}</p>}
                </div>
                <div className="flex shrink-0 flex-col items-end gap-1">
                  <span className="text-sm font-semibold tabular-nums text-fg">{formatBRL(p.status === 'CLEARED' ? p.cleared_amount : p.amount)}</span>
                  {d ? <Badge tone={disputeProgress(d).tone}>Contestação {disputeProgress(d).label}</Badge>
                    : p.status === 'CLEARED' && Number(p.refunded_amount.amount) < Number(p.cleared_amount.amount)
                      ? <Button variant="ghost" size="sm" onClick={() => setDisputing(p)}>Contestar</Button>
                      : p.status === 'APPROVED' && <Badge tone="slate">Pendente</Badge>}
                </div>
              </li>
            )
          })}
        </ul>
      )}
      <Modal open={!!disputing} onClose={() => setDisputing(null)} title="Contestar compra">
        {disputing && <DisputeForm base={base} purchase={disputing} onDone={() => {
          setDisputing(null)
          qc.invalidateQueries({ queryKey: ['purchases', card.id] })
          qc.invalidateQueries({ queryKey: ['cards', accountId] })
        }} />}
      </Modal>
    </Panel>
  )
}

function CardView({ accountId, card }: { accountId: string; card: Card }) {
  const qc = useQueryClient()
  const { confirm, modal } = useStepUp()
  const [details, setDetails] = useState<CardDetails | null>(null)
  const [error, setError] = useState('')
  const base = `/v1/accounts/${accountId}/cards/${card.id}`
  const refresh = () => qc.invalidateQueries({ queryKey: ['cards', accountId] })
  const reveal = async () => {
    if (details) return details
    const d = await api<CardDetails>('POST', `${base}/reveal`, { stepUp: await confirm() })
    setDetails(d)
    return d
  }
  const show = useMutation({ mutationFn: reveal, onError: (e) => setError(e instanceof Error && e.message === 'cancelled' ? '' : errorMessage(e)) })
  const block = useMutation({
    mutationFn: () => card.status === 'ACTIVE' ? api('POST', `${base}/block`, { body: { reason: 'Bloqueado pelo cliente' } }) : api('POST', `${base}/unblock`),
    onSuccess: refresh,
  })
  const compromised = card.status_reason === 'FRAUD_SUSPECTED'
  const temporary = card.kind === 'TEMPORARY'
  const [now] = useState(Date.now) // when the screen opened
  const expired = temporary && !!card.valid_until && Date.parse(card.valid_until) <= now
  const spent = temporary && (card.status_reason === 'USED' || expired)
  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <div className="space-y-5">
        <div data-reveal className="mx-auto max-w-md">
          <BankCard holder={card.holder_name} last4={card.last4}
            expiry={`${String(card.expiry_month).padStart(2, '0')}/${String(card.expiry_year).slice(2)}`}
            skin={card.status !== 'ACTIVE' ? 'blocked' : temporary ? 'temporary' : 'debit'}
            label={temporary ? 'Temporário' : card.kind === 'VIRTUAL' ? 'Virtual' : 'Físico'}
            revealed={details} />
        </div>
        <div data-reveal className="grid grid-cols-2 gap-3">
          {details ? <Button variant="secondary" icon={EyeOff} onClick={() => setDetails(null)}>Ocultar dados</Button>
            : <Button variant="secondary" icon={Eye} loading={show.isPending} onClick={() => show.mutate()} disabled={card.status !== 'ACTIVE'}>Ver dados</Button>}
          {card.status !== 'CANCELLED' && (
            <Button variant={card.status === 'ACTIVE' ? 'danger' : 'primary'} icon={card.status === 'ACTIVE' ? Lock : LockOpen} loading={block.isPending}
              disabled={compromised || spent} onClick={() => block.mutate()}>
              {card.status === 'ACTIVE' ? 'Bloquear' : 'Desbloquear'}
            </Button>
          )}
        </div>
        {temporary && (spent
          ? <Alert tone="amber">{card.status_reason === 'USED' ? 'Este cartão temporário já foi usado na compra para a qual foi criado.' : 'Este cartão temporário expirou sem ser usado.'}</Alert>
          : <Alert tone="brand">Uso único: será cancelado depois da primeira compra aprovada. Válido até {new Date(card.valid_until!).toLocaleString('pt-BR', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' })}.</Alert>)}
        {compromised
          ? <Alert tone="amber">Bloqueamos este cartão por segurança depois da sua contestação. Peça um novo cartão virtual.</Alert>
          : card.status === 'BLOCKED' && <Alert tone="amber">Cartão bloqueado: compras são recusadas até você desbloquear.</Alert>}
        <Alert>{error}</Alert>
        <SimulatePurchase card={card} reveal={reveal} />
      </div>
      <div className="space-y-6">
        <CardSecurityControlsPanel card={card} onChange={refresh} compromised={compromised} spent={spent} />
        <Purchases accountId={accountId} card={card} />
        {!temporary && <Wallets accountId={accountId} card={card} confirm={confirm} />}
      </div>
      {modal}
    </div>
  )
}

export function CardsPage() {
  const account = useAccount()
  const qc = useQueryClient()
  const [selected, setSelected] = useState<string | null>(null)
  const [error, setError] = useState('')
  const cards = useQuery({
    queryKey: ['cards', account?.id],
    enabled: !!account,
    queryFn: async () => (await api<{ cards: Card[] }>('GET', `/v1/accounts/${account!.id}/cards`)).cards,
  })
  const issue = useMutation({
    mutationFn: (kind: Card['kind']) => api<Card>('POST', `/v1/accounts/${account!.id}/cards`, { body: { kind }, idempotent: true }),
    onSuccess: (c) => { setSelected(c.id); setError(''); qc.invalidateQueries({ queryKey: ['cards', account?.id] }) },
    onError: (e) => setError(errorMessage(e)),
  })
  if (!account || cards.isLoading) return <Loading />
  const list = cards.data ?? []
  const card = list.find((c) => c.id === selected) ?? list[0]
  return (
    <div className="space-y-6">
      <PageTitle subtitle="Débito na conta e, com o crédito ativo, também no crédito.">Cartões</PageTitle>
      {list.length === 0 ? (
        <Panel>
          <Empty icon={Wifi}>Você ainda não tem cartão. O virtual fica pronto na hora.</Empty>
          <div className="flex flex-wrap justify-center gap-2 pb-2">
            <Button icon={Plus} loading={issue.isPending} onClick={() => issue.mutate('VIRTUAL')}>Criar cartão virtual</Button>
            <Button variant="secondary" icon={Nfc} loading={issue.isPending} onClick={() => issue.mutate('PHYSICAL')}>Pedir cartão físico</Button>
          </div>
        </Panel>
      ) : (
        <>
          <div data-reveal className="flex flex-wrap items-center gap-2">
            {list.map((c) => (
              <button key={c.id} onClick={() => setSelected(c.id)}
                className={cx('flex items-center gap-2 rounded-xl px-3.5 py-2 text-sm font-semibold ring-1 transition',
                  c.id === card.id ? 'bg-fg text-bg ring-fg' : 'bg-surface text-fg-2 ring-line hover:ring-line-strong')}>
                {c.kind === 'TEMPORARY' ? <Timer className="size-4" /> : c.kind === 'VIRTUAL' ? <Globe className="size-4" /> : <Nfc className="size-4" />}
                {c.kind === 'TEMPORARY' ? 'Temporário' : c.kind === 'VIRTUAL' ? 'Virtual' : 'Físico'} •••• {c.last4}
                {c.status === 'CANCELLED' && <span className="text-xs font-normal opacity-70">· {c.status_reason === 'USED' ? 'usado' : 'cancelado'}</span>}
              </button>
            ))}
            <Button variant="ghost" size="sm" icon={Plus} loading={issue.isPending} onClick={() => issue.mutate('VIRTUAL')}>Novo virtual</Button>
            <Button variant="ghost" size="sm" icon={Timer} loading={issue.isPending} onClick={() => issue.mutate('TEMPORARY')}>Cartão temporário</Button>
          </div>
          <Alert>{error}</Alert>
          <CardView key={card.id} accountId={account.id} card={card} />
        </>
      )}
    </div>
  )
}
