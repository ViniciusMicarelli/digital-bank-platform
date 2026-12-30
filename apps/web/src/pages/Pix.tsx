import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import QRCode from 'qrcode'
import { Check, Copy, IdCard, KeyRound, Mail, QrCode, ShieldAlert, Smartphone, Star, Trash2, type LucideIcon } from 'lucide-react'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { gsap, reducedMotion, useGSAP } from '../lib/motion'
import { useSearchParams } from 'react-router'
import { useAccount } from '../app/queries'
import { MoneyField } from '../components/MoneyField'
import { CopyButton } from '../components/CopyButton'
import { MoneyActionConfirmation } from '../components/MoneyActionConfirmation'
import { Alert, Amount, Badge, Button, Empty, Field, IconTile, Loading, Modal, PageTitle, Panel, Sandbox, Select, Tabs, Toggle } from '../components/ui'
import { resolveTab, tabButtonId } from '../lib/tabs'
import { dateTimeBR } from '../lib/format'
import { api } from '../lib/api'
import { createSubmissionKey } from '../lib/idempotency'
import { withMinDuration } from '../lib/actionTiming'
import { contestationReasons, contestationStep, contestationTextMax, contestationTone, contestationStatusLabels, errorMessage, formatBRL, mergeParams, type Money, type Party, type PixContact, type PixContestation, type PixKey, type PixTransfer } from '@bank/core'

type Tab = 'enviar' | 'cobrar' | 'pagar' | 'chaves' | 'historico' | 'contestacoes'
const pixTabs: [Tab, string][] = [['enviar', 'Enviar'], ['cobrar', 'Cobrar'], ['pagar', 'Pagar QR Code'], ['chaves', 'Minhas chaves'], ['historico', 'Histórico'], ['contestacoes', 'Contestações']]
const pixPanelId = 'pix-tabpanel'

function usePixKeys(accountId?: string) {
  return useQuery({
    queryKey: ['pix', accountId, 'keys'],
    enabled: !!accountId,
    queryFn: async () => (await api<{ keys: PixKey[] }>('GET', `/v1/accounts/${accountId}/pix/keys`)).keys,
  })
}

const keyIcons: Record<string, LucideIcon> = { EMAIL: Mail, PHONE: Smartphone, CPF: IdCard, EVP: KeyRound }

function Avatar({ name }: { name: string }) {
  const p = name.split(' ').filter(Boolean)
  return <span className="grid size-12 shrink-0 place-items-center rounded-full bg-brand-soft text-sm font-bold text-brand-strong">{(p[0]?.[0] ?? '') + (p.at(-1)?.[0] ?? '')}</span>
}

function useContestations(accountId: string, role: 'payer' | 'receiver') {
  return useQuery({
    queryKey: ['pix', accountId, 'contestations', role],
    queryFn: async () => (await api<{ contestations: PixContestation[] }>('GET', `/v1/accounts/${accountId}/pix/contestations${role === 'receiver' ? '?role=receiver' : ''}`)).contestations,
    refetchInterval: 20_000,
  })
}


/** Asks the bank to contest a sent Pix: the money still on the receiver's account is blocked during the analysis. */
function ContestPix({ accountId, transfer, onClose }: { accountId: string; transfer: PixTransfer | null; onClose: () => void }) {
  const qc = useQueryClient()
  const [, setParams] = useSearchParams()
  const [reason, setReason] = useState('SCAM')
  const [description, setDescription] = useState('')
  const [error, setError] = useState('')
  const submissionKey = useRef(createSubmissionKey()).current
  const open = useMutation({
    mutationFn: (idempotent: string) => withMinDuration(api('POST', `/v1/accounts/${accountId}/pix/transfers/${transfer!.id}/contestations`, { body: { reason, description }, idempotent })),
    onSuccess: () => {
      submissionKey.reset()
      qc.invalidateQueries({ queryKey: ['pix'] })
      onClose()
      setParams((p) => mergeParams(p, { aba: 'contestacoes' }))
    },
    onError: (e) => setError(errorMessage(e)),
  })
  return (
    <Modal open={!!transfer} onClose={onClose} title="Contestar Pix">
      <form onSubmit={(e) => { e.preventDefault(); setError(''); open.mutate(submissionKey.forSubmission(JSON.stringify([transfer?.id, reason, description]))) }} className="space-y-4">
        <p className="text-sm text-fg-2">Pix de {formatBRL(transfer?.amount)} para {transfer?.counterparty.name}. Se ainda houver saldo na conta de quem recebeu, esse valor fica bloqueado até a análise.</p>
        <Select label="O que aconteceu?" data-autofocus value={reason} onChange={(e) => setReason(e.target.value)}>
          {Object.entries(contestationReasons).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
        </Select>
        <Field label="Conte mais (opcional)" maxLength={contestationTextMax} value={description} onChange={(e) => setDescription(e.target.value)} />
        <Alert tone="amber">Simulação: os prazos e limites deste fluxo são do banco de testes, não as regras oficiais do Banco Central.</Alert>
        <Alert>{error}</Alert>
        <Button type="submit" loading={open.isPending}>Contestar Pix</Button>
      </form>
    </Modal>
  )
}

function Tracking({ c }: { c: PixContestation }) {
  const { block, decision } = contestationStep(c, formatBRL)
  const steps: [string, boolean][] = [['Contestação aberta', true], block, decision]
  return (
    <ol aria-label="Andamento" className="mt-3 space-y-1.5 text-sm">
      {steps.map(([label, done]) => (
        <li key={label} className={done ? 'flex items-center gap-2 text-fg' : 'flex items-center gap-2 text-subtle'}>
          <Check aria-hidden className={done ? 'size-4 text-brand' : 'size-4 opacity-30'} />
          <span>{label}{done ? '' : ' (aguardando)'}</span>
        </li>
      ))}
    </ol>
  )
}

function Contestations({ accountId }: { accountId: string }) {
  const mine = useContestations(accountId, 'payer')
  const notices = useContestations(accountId, 'receiver')
  return (
    <div className="space-y-6">
      <Panel title="Pix que você contestou" icon={ShieldAlert}>
        {mine.isLoading ? <Loading /> : !mine.data?.length ? <Empty icon={ShieldAlert}>Você não contestou nenhum Pix. Para contestar, use o Histórico, em Enviados.</Empty> : (
          <ul className="-my-1 divide-y divide-line">
            {mine.data.map((c) => (
              <li key={c.id} className="py-4">
                <div className="flex flex-wrap items-center gap-2">
                  <p className="min-w-0 flex-1 text-sm font-semibold">{formatBRL(c.amount)} · {c.reason ? contestationReasons[c.reason] : ''}</p>
                  <Badge tone={contestationTone[c.status]}>{contestationStatusLabels[c.status]}</Badge>
                </div>
                <p className="text-xs text-muted">Aberta em {dateTimeBR(c.created_at)}{c.status === 'BLOCKED' && c.analysis_deadline_at ? ` · decisão até ${dateTimeBR(c.analysis_deadline_at)}` : ''}</p>
                {c.unrecoverable && c.unrecoverable.amount !== '0.00' && <p className="text-xs text-muted">{formatBRL(c.unrecoverable)} já tinham saído da conta de quem recebeu e não podem ser bloqueados.</p>}
                {c.decision_reason && <p className="text-xs text-fg-2">Motivo da decisão: {c.decision_reason}</p>}
                <Tracking c={c} />
              </li>
            ))}
          </ul>
        )}
      </Panel>
      {!!notices.data?.length && (
        <Panel title="Valores bloqueados na sua conta" icon={ShieldAlert}>
          <ul className="-my-1 divide-y divide-line">
            {notices.data.map((c) => (
              <li key={c.id} className="py-3">
                <div className="flex flex-wrap items-center gap-2">
                  <p className="min-w-0 flex-1 text-sm font-semibold">{c.status === 'REQUESTED' ? 'Verificando o valor' : `${formatBRL(c.blocked)} ${c.released ? 'liberado' : c.status === 'RETURNED' ? 'devolvido ao pagador' : 'bloqueado'}`}</p>
                  <Badge tone={contestationTone[c.status]}>{contestationStatusLabels[c.status]}</Badge>
                </div>
                <p className="text-xs text-muted">Contestação de um Pix recebido, em {dateTimeBR(c.created_at)}.{c.status === 'BLOCKED' && c.analysis_deadline_at ? ` O banco decide até ${dateTimeBR(c.analysis_deadline_at)}.` : ''} Se for recusada, o valor volta para você.</p>
              </li>
            ))}
          </ul>
        </Panel>
      )}
    </div>
  )
}

function useContested(accountId: string) {
  return new Set((useContestations(accountId, 'payer').data ?? []).map((c) => c.transfer_id))
}

function Receipt({ t, title }: { t: PixTransfer; title: string }) {
  const root = useRef<HTMLDivElement>(null)
  useGSAP(() => {
    if (reducedMotion()) return
    gsap.timeline()
      .from('[data-check]', { scale: 0, rotate: -90, duration: 0.6, ease: 'back.out(2)' })
      .from('[data-line]', { y: 10, autoAlpha: 0, stagger: 0.07, duration: 0.4, ease: 'power2.out' }, '-=0.2')
  }, { scope: root })
  return (
    <div ref={root} className="space-y-2 py-4 text-center">
      <div data-check className="mx-auto mb-4 grid size-16 place-items-center rounded-full bg-brand text-brand-fg shadow-[0_10px_30px_-8px_var(--brand)]"><Check className="size-8" strokeWidth={3} /></div>
      <p data-line className="font-semibold text-fg">{title}</p>
      <p data-line className="tabular text-4xl font-bold tracking-tight text-fg">{formatBRL(t.amount)}</p>
      <p data-line className="text-sm text-fg-2">{t.counterparty.name} · {t.counterparty.bank}</p>
      {t.status !== 'COMPLETED' && <Badge tone="amber">Em processamento</Badge>}
    </div>
  )
}

function useContacts(accountId: string) {
  return useQuery({
    queryKey: ['pix', accountId, 'contacts'],
    queryFn: async () => (await api<{ contacts: PixContact[] }>('GET', `/v1/accounts/${accountId}/pix/contacts`)).contacts,
  })
}

/** Favorites and recent receivers, one tap to send again. */
function Contacts({ accountId, onPick }: { accountId: string; onPick: (key: string) => void }) {
  const contacts = useContacts(accountId)
  if (!contacts.data?.length) return null
  return (
    <div className="mb-5">
      <p className="mb-2 text-xs font-medium text-muted">Contatos</p>
      <ul className="no-scrollbar -mx-1 flex gap-3 overflow-x-auto px-1 pb-1">
        {contacts.data.map((c) => (
          <li key={c.key}>
            <button type="button" onClick={() => onPick(c.key)} title={c.key}
              className="flex w-20 flex-col items-center gap-1.5 rounded-2xl py-2 text-center transition hover:bg-surface-2">
              <span className="relative">
                <Avatar name={c.nickname || c.name || c.key} />
                {c.favorite && <Star className="absolute -right-1 -bottom-1 size-4 fill-warning text-warning" />}
              </span>
              <span className="w-full truncate text-xs font-medium text-fg">{c.nickname || c.name.split(' ')[0] || c.key}</span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  )
}

function FavoriteToggle({ accountId, pixKey }: { accountId: string; pixKey: string }) {
  const qc = useQueryClient()
  const contacts = useContacts(accountId)
  const [naming, setNaming] = useState(false)
  const [nickname, setNickname] = useState('')
  const norm = (k: string) => k.toLowerCase().replace(/[^a-z0-9@.]/g, '')
  const favorite = contacts.data?.find((c) => norm(c.key) === norm(pixKey))?.favorite
  const refresh = () => qc.invalidateQueries({ queryKey: ['pix', accountId, 'contacts'] })
  const save = useMutation({
    mutationFn: () => api('PUT', `/v1/accounts/${accountId}/pix/contacts/favorites`, { body: { key: pixKey, nickname } }),
    onSuccess: () => { setNaming(false); refresh() },
  })
  const remove = useMutation({
    mutationFn: () => api('DELETE', `/v1/accounts/${accountId}/pix/contacts/favorites?key=${encodeURIComponent(pixKey)}`),
    onSuccess: refresh,
  })
  if (favorite) return <Button type="button" variant="ghost" size="sm" icon={Star} loading={remove.isPending} onClick={() => remove.mutate()}>Remover dos favoritos</Button>
  if (!naming) return <Button type="button" variant="ghost" size="sm" icon={Star} onClick={() => setNaming(true)}>Favoritar</Button>
  return (
    <div className="flex items-end gap-2">
      <div className="flex-1"><Field label="Apelido (opcional)" maxLength={30} value={nickname} onChange={(e) => setNickname(e.target.value)} /></div>
      <Button type="button" size="sm" loading={save.isPending} onClick={() => save.mutate()}>Salvar</Button>
    </div>
  )
}

function SendPix({ accountId }: { accountId: string }) {
  const qc = useQueryClient()
  const [key, setKey] = useState('')
  const [amount, setAmount] = useState<string | null>(null)
  const [description, setDescription] = useState('')
  const [owner, setOwner] = useState<Party | null>(null)
  const [done, setDone] = useState<PixTransfer | null>(null)
  const [contesting, setContesting] = useState<PixTransfer | null>(null)
  const [error, setError] = useState('')
  const [confirming, setConfirming] = useState(false)
  const submissionKey = useRef(createSubmissionKey()).current

  const lookup = useMutation({
    mutationFn: (k: string = key) => api<{ owner: Party }>('GET', `/v1/pix/keys/${encodeURIComponent(k.trim())}`),
    onSuccess: (r) => { setOwner(r.owner); setError('') },
    onError: (e) => setError(errorMessage(e)),
  })
  const send = useMutation({
    mutationFn: (idempotent: string) => withMinDuration(api<PixTransfer>('POST', `/v1/accounts/${accountId}/pix/transfers`, { body: { key: key.trim(), amount, description }, idempotent })),
    onSuccess: (t) => { submissionKey.reset(); setDone(t); for (const k of ['balance', 'statement', 'pix']) qc.invalidateQueries({ queryKey: [k] }) },
    onError: (e) => setError(errorMessage(e)),
  })
  const reset = () => { setKey(''); setOwner(null); setDone(null); setError(''); submissionKey.reset() }

  if (done) {
    return (
      <Panel>
        <Receipt t={done} title="Pix enviado" />
        <div className="mt-6 grid gap-2">
          {done.status === 'COMPLETED' && <Button variant="ghost" icon={ShieldAlert} onClick={() => setContesting(done)}>Contestar Pix</Button>}
          <Button className="w-full" variant="secondary" onClick={reset}>Novo Pix</Button>
        </div>
        <ContestPix accountId={accountId} transfer={contesting} onClose={() => setContesting(null)} />
      </Panel>
    )
  }

  return (
    <Panel title="Enviar Pix">
      {!owner ? (
        <form onSubmit={(e) => { e.preventDefault(); lookup.mutate(key) }} className="space-y-4">
          <Contacts accountId={accountId} onPick={(k) => { setKey(k); lookup.mutate(k) }} />
          <Field label="Chave Pix" placeholder="CPF, e-mail, celular ou chave aleatória" required value={key} onChange={(e) => setKey(e.target.value)} />
          <Alert>{error}</Alert>
          <Button type="submit" loading={lookup.isPending}>Continuar</Button>
        </form>
      ) : (
        <form onSubmit={(e) => { e.preventDefault(); setError(''); setConfirming(true) }} className="space-y-4">
          <div className="flex items-center gap-3 rounded-2xl bg-surface-2 p-4 text-sm">
            <Avatar name={owner.name} />
            <div className="min-w-0"><p className="truncate font-semibold text-fg">{owner.name}</p><p className="text-muted">{owner.document} · {owner.bank}</p></div>
          </div>
          <FavoriteToggle accountId={accountId} pixKey={key.trim()} />
          <MoneyField label="Valor" onValue={setAmount} />
          <Field label="Mensagem (opcional)" maxLength={140} value={description} onChange={(e) => setDescription(e.target.value)} />
          <Alert>{error}</Alert>
          <div className="flex gap-2">
            <Button type="submit" loading={send.isPending} disabled={!amount}>Enviar {amount ? formatBRL(amount) : ''}</Button>
            <Button type="button" variant="ghost" onClick={reset}>Voltar</Button>
          </div>
        </form>
      )}
      <MoneyActionConfirmation
        open={confirming}
        title="Confirmar Pix"
        details={[
          { label: 'Tipo', value: 'Transferência Pix' },
          { label: 'Valor', value: amount ? formatBRL(amount) : '—' },
          { label: 'Destino', value: owner?.name ?? '—' },
          { label: 'Banco', value: owner?.bank ?? '—' },
        ]}
        pending={send.isPending}
        error={error}
        onCancel={() => setConfirming(false)}
        onConfirm={async () => { setError(''); await send.mutateAsync(submissionKey.forSubmission(JSON.stringify([key.trim(), amount, description]))) }}
      />
    </Panel>
  )
}

function ChargePix({ accountId, keys }: { accountId: string; keys: PixKey[] }) {
  const [key, setKey] = useState(keys[0]?.value ?? '')
  const [amount, setAmount] = useState<string | null>(null)
  const [description, setDescription] = useState('')
  const [oneTime, setOneTime] = useState(true)
  const [qr, setQr] = useState<{ payload: string; image: string; txid?: string; expires_at?: string } | null>(null)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)
  const create = useMutation({
    mutationFn: () => api<{ txid?: string; payload: string; expires_at?: string }>('POST', `/v1/accounts/${accountId}/pix/qr-codes`, {
      body: {
        key,
        amount: amount ?? undefined,
        description: description.trim() || 'Cobrança',
        one_time: oneTime,
        dynamic: oneTime,
        expires_in_seconds: oneTime ? 3600 : 0,
      },
    }),
    onSuccess: async (r) => {
      setError('')
      setQr({
        payload: r.payload,
        image: await QRCode.toDataURL(r.payload, { margin: 1, width: 240 }),
        txid: r.txid,
        expires_at: r.expires_at,
      })
    },
    onError: (e) => setError(errorMessage(e)),
  })
  if (keys.length === 0) return <Panel><Empty>Cadastre uma chave Pix para cobrar.</Empty></Panel>
  return (
    <Panel title="Cobrar com QR Code">
      {qr ? (
        <div className="space-y-4 text-center">
          <div className="mx-auto w-fit rounded-3xl bg-white p-4 shadow-card ring-1 ring-line">
            <img src={qr.image} alt="QR Code Pix" className="size-56" />
          </div>
          <p className="text-sm text-fg-2">
            {amount ? formatBRL(amount) : 'Valor livre'} · {oneTime ? 'dinâmico, uso único (vale 1 hora)' : 'pode ser pago várias vezes'}
          </p>
          {qr.expires_at && <p className="text-xs text-muted">Expira em {dateTimeBR(qr.expires_at)}</p>}
          <div className="flex justify-center gap-2">
            <Button variant="secondary" icon={copied ? Check : Copy} onClick={async () => { await navigator.clipboard.writeText(qr.payload); setCopied(true) }}>
              {copied ? 'Copiado!' : 'Copiar Pix copia e cola'}
            </Button>
            <Button variant="ghost" onClick={() => { setQr(null); setCopied(false) }}>Nova cobrança</Button>
          </div>
        </div>
      ) : (
        <form onSubmit={(e: FormEvent) => { e.preventDefault(); setError(''); create.mutate() }} className="space-y-4">
          <Select label="Receber na chave" value={key} onChange={(e) => setKey(e.target.value)}>
            {keys.map((k) => <option key={k.id} value={k.value}>{k.type} · {k.value}</option>)}
          </Select>
          <MoneyField label="Valor (opcional)" optional onValue={setAmount} hint="Sem valor, quem paga escolhe." />
          <Field label="Descrição (opcional)" maxLength={140} value={description} onChange={(e) => setDescription(e.target.value)} />
          <Toggle label="Uso único" description="O QR Code dinâmico só pode ser pago uma vez e expira em 1 hora." checked={oneTime} onChange={setOneTime} />
          <Alert>{error}</Alert>
          <Button type="submit" icon={QrCode} loading={create.isPending}>Gerar QR Code</Button>
        </form>
      )}
    </Panel>
  )
}

interface Decoded { key?: string; receiver: Party; amount?: Money; txid?: string; description: string; one_time: boolean; issued_here?: boolean }

function PayQR({ accountId }: { accountId: string }) {
  const qc = useQueryClient()
  const [payload, setPayload] = useState('')
  const [decoded, setDecoded] = useState<Decoded | null>(null)
  const [amount, setAmount] = useState<string | null>(null)
  const [done, setDone] = useState<PixTransfer | null>(null)
  const [error, setError] = useState('')
  const [confirming, setConfirming] = useState(false)
  const submissionKey = useRef(createSubmissionKey()).current
  const reset = () => {
    setPayload('')
    setDecoded(null)
    setAmount(null)
    setDone(null)
    setError('')
    setConfirming(false)
    submissionKey.reset()
  }
  const decode = useMutation({
    mutationFn: () => api<Decoded>('POST', '/v1/pix/qr-codes/decode', { body: { payload: payload.trim() } }),
    onSuccess: (d) => { setDecoded(d); setAmount(null); setError('') },
    onError: (e) => setError(errorMessage(e)),
  })
  const pay = useMutation({
    mutationFn: (idempotent: string) => withMinDuration(api<PixTransfer>('POST', `/v1/accounts/${accountId}/pix/qr-payments`, {
      body: { payload: payload.trim(), amount: decoded?.amount ? undefined : amount },
      idempotent,
    })),
    onSuccess: (t) => {
      submissionKey.reset()
      setConfirming(false)
      setDone(t)
      for (const k of ['balance', 'statement', 'pix']) qc.invalidateQueries({ queryKey: [k] })
    },
    onError: (e) => setError(errorMessage(e)),
  })
  if (done) {
    return (
      <Panel>
        <Receipt t={done} title="QR Code pago" />
        <div className="mt-6">
          <Button className="w-full" variant="secondary" onClick={reset}>Pagar outro QR Code</Button>
        </div>
      </Panel>
    )
  }
  return (
    <Panel title="Pagar QR Code">
      {!decoded ? (
        <form onSubmit={(e) => { e.preventDefault(); setError(''); decode.mutate() }} className="space-y-4">
          <label className="block">
            <span className="mb-1 block text-sm font-medium text-fg-2">Pix copia e cola</span>
            <textarea required rows={4} value={payload} onChange={(e) => setPayload(e.target.value)}
              className="block w-full rounded-xl border-0 bg-surface px-3.5 py-3 font-mono text-xs text-fg ring-1 ring-line-strong focus:ring-2 focus:ring-brand focus:outline-none" />
          </label>
          <Alert>{error}</Alert>
          <Button type="submit" loading={decode.isPending}>Ler código</Button>
        </form>
      ) : (
        <div className="space-y-4">
          <div className="rounded-xl bg-surface-2 p-4 text-sm">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <p className="font-semibold">{decoded.receiver.name}</p>
              {decoded.one_time && <Badge tone="brand">Uso único</Badge>}
            </div>
            <p className="text-fg-2">{decoded.receiver.document} · {decoded.receiver.bank}</p>
            {decoded.description && <p className="mt-1 text-xs text-muted">{decoded.description}</p>}
            {decoded.amount && <p className="tabular mt-2 text-2xl font-bold">{formatBRL(decoded.amount)}</p>}
          </div>
          {!decoded.amount && <MoneyField label="Valor" onValue={setAmount} />}
          <Alert>{error}</Alert>
          <div className="flex gap-2">
            <Button disabled={!decoded.amount && !amount} onClick={() => { setError(''); setConfirming(true) }}>Pagar</Button>
            <Button type="button" variant="ghost" onClick={() => { setDecoded(null); setAmount(null); setError('') }}>Trocar código</Button>
          </div>
        </div>
      )}
      <MoneyActionConfirmation
        open={confirming}
        title="Confirmar pagamento Pix"
        details={[
          { label: 'Tipo', value: 'Pagamento por QR Code' },
          { label: 'Valor', value: formatBRL(decoded?.amount ?? amount ?? undefined) },
          { label: 'Destino', value: decoded?.receiver.name ?? '—' },
          { label: 'Banco', value: decoded?.receiver.bank ?? '—' },
          ...(decoded?.description ? [{ label: 'Descrição', value: decoded.description }] : []),
        ]}
        pending={pay.isPending}
        error={error}
        onCancel={() => setConfirming(false)}
        onConfirm={async () => {
          setError('')
          await pay.mutateAsync(submissionKey.forSubmission(JSON.stringify([accountId, payload.trim(), decoded?.amount?.amount ?? amount])))
        }}
      />
    </Panel>
  )
}

function Keys({ accountId, keys }: { accountId: string; keys: PixKey[] }) {
  const qc = useQueryClient()
  const [type, setType] = useState<PixKey['type']>('EMAIL')
  const [value, setValue] = useState('')
  const [error, setError] = useState('')
  const refresh = () => qc.invalidateQueries({ queryKey: ['pix', accountId, 'keys'] })
  const add = useMutation({
    mutationFn: () => api('POST', `/v1/accounts/${accountId}/pix/keys`, { body: { type, value: type === 'EVP' ? '' : value.trim() } }),
    onSuccess: () => { setValue(''); setError(''); refresh() },
    onError: (e) => setError(errorMessage(e)),
  })
  const remove = useMutation({ mutationFn: (id: string) => api('DELETE', `/v1/accounts/${accountId}/pix/keys/${id}`), onSuccess: refresh })
  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <Panel title="Minhas chaves">
        {keys.length === 0 ? <Empty>Nenhuma chave cadastrada.</Empty> : (
          <ul className="-my-1 divide-y divide-line">
            {keys.map((k) => (
              <li key={k.id} className="flex items-center gap-3 py-3">
                <IconTile icon={keyIcons[k.type] ?? KeyRound} tone="brand" />
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-semibold text-fg">{k.value}</p>
                  <p className="text-xs text-muted">{{ EMAIL: 'E-mail', PHONE: 'Celular', CPF: 'CPF', EVP: 'Chave aleatória' }[k.type]}</p>
                </div>
                <CopyButton value={k.value} label={`chave Pix ${k.value}`} />
                <Button variant="ghost" size="sm" icon={Trash2} onClick={() => remove.mutate(k.id)}>Excluir</Button>
              </li>
            ))}
          </ul>
        )}
      </Panel>
      <Panel title="Cadastrar chave">
        <form onSubmit={(e) => { e.preventDefault(); add.mutate() }} className="space-y-4">
          <Select label="Tipo" value={type} onChange={(e) => setType(e.target.value as PixKey['type'])}>
            <option value="EMAIL">E-mail</option>
            <option value="PHONE">Celular</option>
            <option value="CPF">CPF</option>
            <option value="EVP">Chave aleatória</option>
          </Select>
          {type !== 'EVP' && (
            <Field label="Chave" required value={value} onChange={(e) => setValue(e.target.value)}
              placeholder={{ EMAIL: 'voce@exemplo.com', PHONE: '+5511912345678', CPF: 'seu CPF' }[type]} />
          )}
          <Alert>{error}</Alert>
          <Button type="submit" loading={add.isPending}>Cadastrar</Button>
        </form>
      </Panel>
    </div>
  )
}

function History({ accountId }: { accountId: string }) {
  const qc = useQueryClient()
  const [direction, setDirection] = useState<'incoming' | 'outgoing'>('incoming')
  const [refunding, setRefunding] = useState<PixTransfer | null>(null)
  const [contesting, setContesting] = useState<PixTransfer | null>(null)
  const contested = useContested(accountId)
  const [amount, setAmount] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [confirming, setConfirming] = useState(false)
  const submissionKey = useRef(createSubmissionKey()).current
  const list = useQuery({
    queryKey: ['pix', accountId, 'transfers', direction],
    queryFn: async () => (await api<{ transfers: PixTransfer[] }>('GET', `/v1/accounts/${accountId}/pix/transfers?direction=${direction}`)).transfers,
  })
  const refund = useMutation({
    mutationFn: (idempotent: string) => withMinDuration(api('POST', `/v1/accounts/${accountId}/pix/transfers/${refunding!.id}/refunds`, { body: { amount, reason: 'Devolução solicitada' }, idempotent })),
    onSuccess: () => { submissionKey.reset(); setRefunding(null); qc.invalidateQueries({ queryKey: ['pix'] }); qc.invalidateQueries({ queryKey: ['balance'] }) },
    onError: (e) => setError(errorMessage(e)),
  })
  return (
    <Panel title="Histórico de Pix" action={
      <Select label="" value={direction} onChange={(e) => setDirection(e.target.value as 'incoming' | 'outgoing')}>
        <option value="incoming">Recebidos</option>
        <option value="outgoing">Enviados</option>
      </Select>}>
      {list.isLoading ? <Loading /> : !list.data?.length ? <Empty>Nada por aqui.</Empty> : (
        <ul className="-my-1 divide-y divide-line">
          {list.data.map((t) => (
            <li key={t.id} className="flex items-center gap-3 py-3">
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium">{t.counterparty.name}</p>
                <p className="text-xs text-muted">{dateTimeBR(t.created_at)} · {t.status === 'COMPLETED' ? 'Concluído' : t.status}
                  {t.refunded && t.refunded.amount !== '0.00' && ` · ${formatBRL(t.refunded)} devolvido`}</p>
              </div>
              <Amount value={t.amount} direction={direction === 'incoming' ? 'CREDIT' : 'DEBIT'} className="text-sm" />
              {direction === 'incoming' && t.status === 'COMPLETED' && (
                <Button variant="ghost" onClick={() => { setRefunding(t); setError('') }}>Devolver</Button>
              )}
              {direction === 'outgoing' && t.status === 'COMPLETED' && (contested.has(t.id)
                ? <Badge tone="amber">Contestado</Badge>
                : <Button variant="ghost" aria-label={`Contestar Pix para ${t.counterparty.name}`} onClick={() => setContesting(t)}>Contestar</Button>)}
            </li>
          ))}
        </ul>
      )}
      <ContestPix accountId={accountId} transfer={contesting} onClose={() => setContesting(null)} />
      <Modal open={!!refunding} onClose={() => setRefunding(null)} title="Devolver Pix">
        <form onSubmit={(e) => { e.preventDefault(); setError(''); setConfirming(true) }} className="space-y-4">
          <p className="text-sm text-fg-2">Para {refunding?.counterparty.name}, até {formatBRL(refunding?.amount)}.</p>
          <MoneyField label="Valor a devolver" onValue={setAmount} />
          <Alert>{error}</Alert>
          <Button type="submit" disabled={!amount}>Continuar</Button>
        </form>
      </Modal>
      <MoneyActionConfirmation
        open={confirming}
        title="Confirmar devolução do Pix"
        details={[
          { label: 'Tipo', value: 'Devolução Pix' },
          { label: 'Valor', value: amount ? formatBRL(amount) : '—' },
          { label: 'Destino', value: refunding?.counterparty.name ?? '—' },
        ]}
        pending={refund.isPending}
        error={error}
        onCancel={() => setConfirming(false)}
        onConfirm={async () => { setError(''); await refund.mutateAsync(submissionKey.forSubmission(JSON.stringify([refunding?.id, amount]))) }}
      />
    </Panel>
  )
}

function ReceiveSandbox({ keys }: { keys: PixKey[] }) {
  const [amount, setAmount] = useState<string | null>(null)
  const [msg, setMsg] = useState('')
  const receive = useMutation({
    mutationFn: () => api('POST', '/v1/sandbox/pix-in', { body: { key: keys[0].value, amount, payer_name: 'Empresa X Ltda' } }),
    onSuccess: () => setMsg(`${formatBRL(amount!)} a caminho — veja a notificação.`),
    onError: (e) => setMsg(errorMessage(e)),
  })
  if (keys.length === 0) return null
  return (
    <Sandbox>
      <form onSubmit={(e) => { e.preventDefault(); receive.mutate() }} className="flex flex-col gap-3 sm:flex-row sm:items-end">
        <div className="flex-1"><MoneyField label={`Receber um Pix de outro banco em ${keys[0].value}`} onValue={setAmount} /></div>
        <Button type="submit" loading={receive.isPending} disabled={!amount}>Receber</Button>
      </form>
      {msg && <p className="mt-2 text-sm text-warning">{msg}</p>}
    </Sandbox>
  )
}

export function PixPage() {
  const account = useAccount()
  const [params, setParams] = useSearchParams()
  const tab = resolveTab(params.get('aba'), pixTabs.map(([id]) => id))
  const keys = usePixKeys(account?.id)
  // A missing or invalid ?aba= is rewritten to the first tab.
  useEffect(() => { if (params.get('aba') !== tab) setParams((p) => mergeParams(p, { aba: tab }), { replace: true }) }, [params, setParams, tab])
  if (!account || keys.isLoading) return <Loading />
  const k = keys.data ?? []
  return (
    <div className="space-y-6">
      <PageTitle subtitle="Transferências instantâneas, 24 horas por dia.">Pix</PageTitle>
      <Tabs<Tab> value={tab} onChange={(t) => setParams((p) => mergeParams(p, { aba: t }))} panelId={pixPanelId} tabs={pixTabs} />
      <div role="tabpanel" id={pixPanelId} aria-labelledby={tabButtonId(pixPanelId, tab)} className="space-y-6">
        {tab === 'enviar' && <SendPix accountId={account.id} />}
        {tab === 'cobrar' && <ChargePix accountId={account.id} keys={k} />}
        {tab === 'pagar' && <PayQR accountId={account.id} />}
        {tab === 'chaves' && <Keys accountId={account.id} keys={k} />}
        {tab === 'historico' && <History accountId={account.id} />}
        {tab === 'contestacoes' && <Contestations accountId={account.id} />}
      </div>
      <ReceiveSandbox keys={k} />
    </div>
  )
}
