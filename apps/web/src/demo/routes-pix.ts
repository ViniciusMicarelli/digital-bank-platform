// Pix: keys, contacts, send, QR codes (a real BR Code, with its CRC), history and refunds.
import type { Party, PixTransfer } from '@bank/core'
import { Reply, cents, dec, fail, money, positive, reject, type Ctx, type PixTransferRec, type Route } from './core'

const contestationView = (x: NonNullable<import('./core').State['contestations']>[number]) => ({
  id: x.id, end_to_end_id: x.id, status: 'BLOCKED', role: 'PAYER', transfer_id: x.transferId, amount: money(x.cents), blocked: money(x.cents),
  unrecoverable: money(0), returned: money(0), reason: x.reason, description: x.description, created_at: x.at, updated_at: x.at,
  analysis_deadline_at: new Date(Date.parse(x.at) + 7 * 86_400_000).toISOString(),
})

export const OWN_CPF = '52998224725'

/** The other banks' customers a visitor can send to (the "DICT" of the demo). */
export const directory: Record<string, Party> = {
  'maria@outrobanco.example': { name: 'Maria Oliveira', document: '***.456.789-**', bank: 'Banco Exemplo' },
  'joao.pereira@email.com': { name: 'João Pereira', document: '***.222.333-**', bank: 'Banco Horizonte' },
  '+5511987654321': { name: 'Carlos Mendes', document: '***.654.321-**', bank: 'Banco Digital X' },
  '11144477735': { name: 'Padaria Pão Quente Ltda', document: '12.345.***/0001-**', bank: 'Banco Exemplo' },
  'loja@cafedaesquina.com.br': { name: 'Café da Esquina Ltda', document: '98.765.***/0001-**', bank: 'Banco Horizonte' },
  'bruno@example.com': { name: 'Bruno Lima', document: '***.111.222-**', bank: 'Digital Bank' },
}

export const normalizeKey = (k: string) => {
  const t = k.trim()
  if (/^[\d.\-/\s]+$/.test(t) && t.replace(/\D/g, '').length === 11) return t.replace(/\D/g, '')
  if (/^\+?[\d\s()-]+$/.test(t)) return `+${t.replace(/\D/g, '')}`
  return t.toLowerCase()
}

const own = (c: Ctx, key: string) => c.s.keys.some((k) => normalizeKey(k.value) === key)

export function resolveKey(c: Ctx, raw: string): Party {
  const key = normalizeKey(raw)
  if (own(c, key)) return { name: c.s.profile.full_name, document: c.s.profile.cpf, bank: 'Digital Bank' }
  return directory[key] ?? fail(404, 'KEY_NOT_FOUND')
}

const accountOf = (name: string) => {
  let h = 7
  for (const ch of name) h = (h * 31 + ch.charCodeAt(0)) >>> 0
  return { cpBranch: '0001', cpNumber: `${10000 + (h % 89999)}-${h % 10}` }
}

const e2e = (c: Ctx) => `E99999999${new Date(c.now()).toISOString().replace(/\D/g, '').slice(0, 12)}${String(c.s.seq).padStart(11, '0')}`

const transferView = (t: PixTransferRec): PixTransfer => ({
  id: t.id, status: t.status, key: t.key, counterparty: { name: t.name, document: t.document, bank: t.bank }, amount: money(t.cents),
  description: t.description, created_at: t.at, ...(t.refundedCents ? { refunded: money(t.refundedCents) } : {}),
})

function touchContact(c: Ctx, key: string, party: Party) {
  const k = normalizeKey(key)
  const hit = c.s.contacts.find((x) => normalizeKey(x.key) === k)
  if (hit) {
    hit.times++
    hit.lastAt = c.iso()
    hit.name = party.name
  } else {
    c.s.contacts.push({ key, name: party.name, bank: party.bank, nickname: '', favorite: false, lastAt: c.iso(), times: 1 })
  }
}

/** Sends a Pix from the account: checks funds and limits, then moves the money. */
export function sendPix(c: Ctx, o: { key: string; to: Party; cents: number; description: string }): PixTransferRec {
  c.assertCanSpend(o.cents, { limits: true })
  const id = c.uid('pix')
  const end = e2e(c)
  c.post({ type: 'PIX_OUT', direction: 'DEBIT', cents: o.cents, counterparty: o.to.name, description: o.description, e2e: end, ...accountOf(o.to.name) })
  c.spent(o.cents, 'TRANSFERS', o.to.name)
  const rec: PixTransferRec = { id, direction: 'outgoing', status: 'COMPLETED', key: o.key, name: o.to.name, document: o.to.document, bank: o.to.bank, cents: o.cents, description: o.description, at: c.iso(), refundedCents: 0 }
  c.s.transfers.push(rec)
  touchContact(c, o.key, o.to)
  c.notify('PIX', 'Pix enviado', `Você enviou ${money(o.cents).amount.replace('.', ',')} reais para ${o.to.name}.`)
  return rec
}

export function receivePix(c: Ctx, o: { key: string; from: Party; cents: number; description: string }): PixTransferRec {
  const id = c.uid('pix')
  c.post({ type: 'PIX_IN', direction: 'CREDIT', cents: o.cents, counterparty: o.from.name, description: o.description, e2e: e2e(c), ...accountOf(o.from.name) })
  const rec: PixTransferRec = { id, direction: 'incoming', status: 'COMPLETED', key: o.key, name: o.from.name, document: o.from.document, bank: o.from.bank, cents: o.cents, description: o.description, at: c.iso(), refundedCents: 0 }
  c.s.transfers.push(rec)
  c.notify('PIX', 'Pix recebido', `${o.from.name} enviou ${dec(o.cents).replace('.', ',')} reais para você.`)
  return rec
}

// ---------------------------------------------------------------- BR Code (EMV merchant-presented QR)

const tlv = (tag: string, value: string) => `${tag}${String(value.length).padStart(2, '0')}${value}`

export function crc16(text: string): string {
  let crc = 0xffff
  for (let i = 0; i < text.length; i++) {
    crc ^= text.charCodeAt(i) << 8
    for (let b = 0; b < 8; b++) crc = crc & 0x8000 ? ((crc << 1) ^ 0x1021) & 0xffff : (crc << 1) & 0xffff
  }
  return crc.toString(16).toUpperCase().padStart(4, '0')
}

const ascii = (s: string, max: number) => s.normalize('NFD').replace(/[^\x20-\x7e]/g, '').slice(0, max)

export function brCode(o: { key: string; name: string; cents: number | null; description: string; txid: string; oneTime: boolean }): string {
  const account = tlv('00', 'br.gov.bcb.pix') + tlv('01', o.key) + (o.description ? tlv('02', ascii(o.description, 40)) : '')
  const body = tlv('00', '01') + tlv('01', o.oneTime ? '12' : '11') + tlv('26', account) + tlv('52', '0000') + tlv('53', '986')
    + (o.cents ? tlv('54', dec(o.cents)) : '') + tlv('58', 'BR') + tlv('59', ascii(o.name, 25)) + tlv('60', 'SAO PAULO') + tlv('62', tlv('05', ascii(o.txid, 25)))
  return body + '6304' + crc16(body + '6304')
}

function parseTlv(text: string): Record<string, string> {
  const out: Record<string, string> = {}
  let i = 0
  while (i < text.length) {
    const tag = text.slice(i, i + 2)
    const len = Number(text.slice(i + 2, i + 4))
    if (!/^\d{2}$/.test(tag) || !Number.isInteger(len) || i + 4 + len > text.length) reject('QR Code inválido.')
    out[tag] = text.slice(i + 4, i + 4 + len)
    i += 4 + len
  }
  return out
}

export function decodeBrCode(raw: string) {
  const payload = raw.trim()
  if (payload.length < 30 || payload.slice(-8, -4) !== '6304' || crc16(payload.slice(0, -4)) !== payload.slice(-4)) reject('QR Code inválido.')
  const top = parseTlv(payload.slice(0, -8))
  const account = parseTlv(top['26'] ?? '')
  if (account['00']?.toLowerCase() !== 'br.gov.bcb.pix' || !account['01']) reject('QR Code inválido.')
  const extra = top['62'] ? parseTlv(top['62']) : {}
  return { key: account['01'], name: top['59'] ?? '', cents: top['54'] ? cents(top['54']) : null, description: account['02'] ?? '', oneTime: top['01'] === '12', txid: extra['05'] ?? '' }
}

/** A ready-made payment request from a fictional café, so a visitor has something to pay. */
export const SAMPLE_QR = brCode({ key: 'loja@cafedaesquina.com.br', name: 'Cafe da Esquina', cents: 1850, description: 'Cafe e pao de queijo', txid: 'CAFE0001', oneTime: false })

const KEY_LIMIT = 5

export const pixRoutes: Route[] = [
  ['GET', '/v1/accounts/:id/pix/keys', (c) => ({ keys: c.s.keys })],
  ['POST', '/v1/accounts/:id/pix/keys', (c, r) => {
    const type = r.body.type as 'CPF' | 'EMAIL' | 'PHONE' | 'EVP'
    if (!['CPF', 'EMAIL', 'PHONE', 'EVP'].includes(type)) reject('Tipo de chave inválido.')
    if (c.s.keys.length >= KEY_LIMIT) fail(409, 'TOO_MANY_KEYS')
    let value = String(r.body.value ?? '').trim()
    if (type === 'EVP') value = crypto.randomUUID()
    else if (type === 'EMAIL') {
      if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value)) reject('E-mail inválido.')
      value = value.toLowerCase()
    } else if (type === 'PHONE') {
      value = normalizeKey(value)
      if (!/^\+55\d{10,11}$/.test(value)) reject('Celular inválido. Use o formato +5511912345678.')
    } else {
      value = value.replace(/\D/g, '')
      if (value !== OWN_CPF) reject('A chave CPF precisa ser a do seu cadastro.')
    }
    const k = normalizeKey(value)
    if (own(c, k) || directory[k]) fail(409, 'KEY_TAKEN')
    const key = { id: c.uid('key'), type, value, created_at: c.iso() }
    c.s.keys.push(key)
    c.save()
    return key
  }],
  ['DELETE', '/v1/accounts/:id/pix/keys/:key', (c, r) => {
    c.s.keys = c.s.keys.filter((k) => k.id !== r.params.key)
    c.save()
    return new Reply(204)
  }],
  ['GET', '/v1/pix/keys/:key', (c, r) => ({ owner: resolveKey(c, r.params.key) })],

  ['POST', '/v1/accounts/:id/pix/transfers', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const to = resolveKey(c, String(r.body.key ?? ''))
    const rec = sendPix(c, { key: String(r.body.key).trim(), to, cents: positive(r.body.amount), description: String(r.body.description ?? '').slice(0, 140) })
    c.save()
    return transferView(rec)
  })],
  ['GET', '/v1/accounts/:id/pix/transfers', (c, r) => {
    const direction = r.query.get('direction') === 'outgoing' ? 'outgoing' : 'incoming'
    return { transfers: c.s.transfers.filter((t) => t.direction === direction).sort((a, b) => (a.at < b.at ? 1 : -1)).map(transferView) }
  }],
  ['POST', '/v1/accounts/:id/pix/transfers/:tid/refunds', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const t = c.s.transfers.find((x) => x.id === r.params.tid)
    if (!t || t.direction !== 'incoming' || t.status !== 'COMPLETED') return fail(422, 'NOT_REFUNDABLE')
    const amount = positive(r.body.amount)
    if (amount > t.cents - t.refundedCents) fail(422, 'REFUND_TOO_LARGE')
    c.assertCanSpend(amount)
    c.post({ type: 'PIX_REFUND', direction: 'DEBIT', cents: amount, counterparty: t.name, description: String(r.body.reason ?? 'Devolução'), e2e: e2e(c), ...accountOf(t.name) })
    t.refundedCents += amount
    c.notify('PIX', 'Pix devolvido', `Você devolveu ${dec(amount).replace('.', ',')} reais para ${t.name}.`)
    c.save()
    return { id: c.uid('ref'), amount: money(amount), status: 'COMPLETED' }
  })],

  // ---- contestation (simulated MED): the demo always finds the whole amount to block
  ['POST', '/v1/accounts/:id/pix/transfers/:tid/contestations', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const t = c.s.transfers.find((x) => x.id === r.params.tid)
    if (!t || t.direction !== 'outgoing' || t.status !== 'COMPLETED') return fail(422, 'NOT_CONTESTABLE')
    c.s.contestations ??= []
    if (c.s.contestations.some((x) => x.transferId === t.id)) return fail(409, 'CONTESTATION_ALREADY_ACTIVE')
    const reason = String(r.body.reason ?? '')
    if (reason !== 'SCAM' && reason !== 'ACCOUNT_TAKEOVER') return fail(400, 'INVALID_REASON')
    const description = String(r.body.description ?? '').trim()
    if ([...description].length > 280) return fail(400, 'DESCRIPTION_TOO_LONG')
    const rec = { id: c.uid('med'), transferId: t.id, reason, description, cents: t.cents, at: new Date().toISOString() }
    c.s.contestations.push(rec)
    c.notify('PIX', 'Contestação aberta', `Bloqueamos ${dec(t.cents).replace('.', ',')} reais na conta de quem recebeu, enquanto o banco analisa.`)
    c.save()
    return contestationView(rec)
  })],
  ['GET', '/v1/accounts/:id/pix/contestations', (c, r) => ({
    contestations: r.query.get('role') === 'receiver' ? [] : (c.s.contestations ?? []).map(contestationView),
  })],

  // ---- contacts
  ['GET', '/v1/accounts/:id/pix/contacts', (c) => ({
    contacts: [...c.s.contacts].sort((a, b) => Number(b.favorite) - Number(a.favorite) || (b.lastAt ?? '').localeCompare(a.lastAt ?? ''))
      .map((x) => ({ key: x.key, name: x.name, bank_name: x.bank, nickname: x.nickname, favorite: x.favorite, last_sent_at: x.lastAt, times_sent: x.times })),
  })],
  ['PUT', '/v1/accounts/:id/pix/contacts/favorites', (c, r) => {
    const key = String(r.body.key ?? '')
    const party = resolveKey(c, key)
    const k = normalizeKey(key)
    let hit = c.s.contacts.find((x) => normalizeKey(x.key) === k)
    if (!hit) {
      hit = { key: key.trim(), name: party.name, bank: party.bank, nickname: '', favorite: false, times: 0 }
      c.s.contacts.push(hit)
    }
    hit.favorite = true
    hit.nickname = String(r.body.nickname ?? '').trim().slice(0, 30)
    c.save()
    return new Reply(204)
  }],
  ['DELETE', '/v1/accounts/:id/pix/contacts/favorites', (c, r) => {
    const k = normalizeKey(r.query.get('key') ?? '')
    for (const x of c.s.contacts) if (normalizeKey(x.key) === k) { x.favorite = false; x.nickname = '' }
    c.save()
    return new Reply(204)
  }],

  // ---- QR codes
  ['POST', '/v1/accounts/:id/pix/qr-codes', (c, r) => {
    const key = String(r.body.key ?? '')
    if (!own(c, normalizeKey(key))) fail(404, 'KEY_NOT_FOUND')
    const amount = r.body.amount ? positive(r.body.amount) : null
    const oneTime = r.body.one_time !== false
    const txid = `DEMO${String(++c.s.seq).padStart(6, '0')}`
    const seconds = Number(r.body.expires_in_seconds) || 0
    const expiresAt = oneTime && seconds ? c.now() + seconds * 1000 : null
    c.s.qrs.push({ txid, key, cents: amount, description: String(r.body.description ?? ''), oneTime, expiresAt, used: false })
    c.save()
    return {
      payload: brCode({ key, name: c.s.profile.full_name, cents: amount, description: String(r.body.description ?? ''), txid, oneTime }),
      txid,
      ...(expiresAt ? { expires_at: new Date(expiresAt).toISOString() } : {}),
    }
  }],
  ['POST', '/v1/pix/qr-codes/decode', (c, r) => {
    const d = decodeBrCode(String(r.body.payload ?? ''))
    const mine = c.s.qrs.find((q) => q.txid === d.txid)
    if (mine && (mine.used || (mine.expiresAt && mine.expiresAt < c.now()))) fail(422, 'QR_CODE_UNAVAILABLE')
    const party = d.key ? (directory[normalizeKey(d.key)] ?? resolveKeyOrAnonymous(c, d.key, d.name)) : { name: d.name, document: '—', bank: '—' }
    return {
      key: d.key,
      receiver: party,
      ...(d.cents ? { amount: money(d.cents) } : {}),
      txid: d.txid,
      description: d.description,
      one_time: d.oneTime,
      issued_here: Boolean(mine),
    }
  }],
  ['POST', '/v1/accounts/:id/pix/qr-payments', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const d = decodeBrCode(String(r.body.payload ?? ''))
    const mine = c.s.qrs.find((q) => q.txid === d.txid)
    if (mine && (mine.used || (mine.expiresAt && mine.expiresAt < c.now()))) fail(422, 'QR_CODE_UNAVAILABLE')
    const amount = d.cents ?? positive(r.body.amount)
    const to = resolveKeyOrAnonymous(c, d.key, d.name)
    const rec = sendPix(c, { key: d.key, to, cents: amount, description: d.description || 'QR Code' })
    if (mine) {
      mine.used = mine.oneTime
      // The money went to the customer's own key: it comes back as a received Pix.
      receivePix(c, { key: mine.key, from: { name: c.s.profile.full_name, document: c.s.profile.cpf, bank: 'Digital Bank' }, cents: amount, description: d.description || 'QR Code' })
    }
    c.save()
    return transferView(rec)
  })],

  // ---- sandbox: "receive a Pix from another bank"
  ['POST', '/v1/sandbox/pix-in', (c, r) => {
    const key = String(r.body.key ?? '')
    if (!own(c, normalizeKey(key))) fail(404, 'KEY_NOT_FOUND')
    receivePix(c, { key, from: { name: String(r.body.payer_name || 'Empresa X Ltda'), document: '**.345.678/0001-**', bank: 'Banco Horizonte' }, cents: positive(r.body.amount), description: 'Pix recebido' })
    c.save()
    return new Reply(204)
  }],
]

function resolveKeyOrAnonymous(c: Ctx, key: string, name: string): Party {
  try { return resolveKey(c, key) } catch { return { name: name || 'Recebedor', document: '—', bank: 'Banco Exemplo' } }
}
