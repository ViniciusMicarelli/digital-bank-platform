import { describe, expect, it } from 'vitest'
import { SAMPLE_QR } from './routes-pix'
import { createServer, type DemoServer } from './server'

// A fixed "now" (a Friday afternoon in Brasília) so the seeded history is the same on every run.
const NOW = Date.parse('2026-12-04T18:00:00Z')

function boot(storage?: Map<string, string>) {
  const mem = storage ?? new Map<string, string>()
  const server = createServer({
    now: () => NOW,
    storage: { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => void mem.set(k, v), removeItem: (k) => void mem.delete(k) },
  })
  return { server, mem }
}

const call = (server: DemoServer, method: string, url: string, body?: unknown, headers: Record<string, string> = {}) =>
  server.handle({ method, url, body, headers: { authorization: 'Bearer demo-access-test', ...headers } })

const ok = <T = any>(server: DemoServer, method: string, url: string, body?: unknown, headers?: Record<string, string>): T => {
  const r = call(server, method, url, body, headers)
  if (r.status >= 300) throw new Error(`${method} ${url} -> ${r.status} ${JSON.stringify(r.json)}`)
  return r.json as T
}
const code = (r: { json?: unknown }) => (r.json as { error: { code: string } }).error.code
const num = (m: { amount: string }) => Number(m.amount)
const ACC = 'acc_demo_ana'

async function stepUp(server: DemoServer) {
  return ok<{ step_up_token: string }>(server, 'POST', '/v1/auth/step-up', { password: 'demo1234' }).step_up_token
}

describe('sign in', () => {
  it('needs the demo credentials, and everything else needs a token', () => {
    const { server } = boot()
    expect(server.handle({ method: 'GET', url: '/v1/accounts' }).status).toBe(401)
    expect(call(server, 'POST', '/v1/auth/login', { email: 'ana@example.com', password: 'wrong' }, {}).status).toBe(401)
    const login = server.handle({ method: 'POST', url: '/v1/auth/login', body: { email: 'ana@example.com', password: 'demo1234' } })
    expect(login.status).toBe(200)
    expect((login.json as { access_token: string }).access_token).toMatch(/^demo-access-/)
    expect(server.handle({ method: 'POST', url: '/v1/auth/refresh', body: { refresh_token: 'demo-refresh' } }).status).toBe(200)
    expect(server.handle({ method: 'POST', url: '/v1/auth/refresh', body: { refresh_token: 'nope' } }).status).toBe(401)
  })
})

describe('the seeded customer', () => {
  it('has a balance that is the sum of her statement, and an item for every kind of money movement', () => {
    const { server } = boot()
    const balance = ok(server, 'GET', `/v1/accounts/${ACC}/balance`)
    const items: { type: string; direction: string; amount: { amount: string } }[] = []
    let cursor = ''
    do {
      const page = ok(server, 'GET', `/v1/accounts/${ACC}/statement?limit=100&cursor=${cursor}`)
      items.push(...page.items)
      cursor = page.next_cursor
    } while (cursor)
    const sum = items.reduce((a, i) => a + (i.direction === 'CREDIT' ? 1 : -1) * num(i.amount), 0)
    expect(sum).toBeCloseTo(num(balance.posted), 2)
    expect(num(balance.available)).toBeGreaterThan(1000)
    const types = new Set(items.map((i) => i.type))
    for (const t of ['PIX_IN', 'PIX_OUT', 'DEBIT_CARD_PURCHASE', 'BOLETO_PAYMENT', 'CREDIT_INVOICE_PAYMENT', 'CARD_REFUND', 'SAVINGS_DEPOSIT']) expect(types.has(t)).toBe(true)
  })

  it('has keys, contacts, cards of three kinds, a credit line with invoices and plans, boxes, budgets and notifications', () => {
    const { server } = boot()
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/pix/keys`).keys).toHaveLength(3)
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/pix/contacts`).contacts.some((c: { favorite: boolean }) => c.favorite)).toBe(true)
    const cards = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards
    expect(cards.map((c: { kind: string }) => c.kind).sort()).toEqual(['PHYSICAL', 'TEMPORARY', 'VIRTUAL'])
    const credit = ok(server, 'GET', `/v1/accounts/${ACC}/credit`)
    expect(num(credit.limit)).toBe(4000)
    expect(num(credit.used) + num(credit.available)).toBeCloseTo(4000, 2)
    const invoices = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices`).invoices
    expect(invoices.map((i: { status: string }) => i.status).sort()).toEqual(['CLOSED', 'OPEN', 'PAID'])
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/installments`).plans[0].installments).toBe(10)
    const savings = ok(server, 'GET', `/v1/accounts/${ACC}/savings`)
    expect(savings.boxes).toHaveLength(1)
    expect(num(savings.yielded)).toBeGreaterThan(0)
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/budgets?month=2026-12`).budgets.length).toBeGreaterThan(0)
    expect(ok(server, 'GET', '/v1/notifications?limit=50').unread_count).toBeGreaterThan(0)
    const spending = ok(server, 'GET', `/v1/accounts/${ACC}/spending?month=2026-11`)
    expect(spending.categories.length).toBeGreaterThan(4)
    expect(num(spending.total)).toBeGreaterThan(num({ amount: '500' }))
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/score`).score).toBeGreaterThan(400)
  })

  it('is the same every time for the same moment', () => {
    expect(JSON.stringify(boot().server.state())).toBe(JSON.stringify(boot().server.state()))
  })
})

describe('Pix contestation', () => {
  it('limits the description to 280 characters, as the backend does', () => {
    const { server } = boot()
    const sent = ok(server, 'POST', `/v1/accounts/${ACC}/pix/transfers`, { key: 'maria@outrobanco.example', amount: '10.00' }, { 'idempotency-key': 'send-0001' })
    const url = `/v1/accounts/${ACC}/pix/transfers/${sent.id}/contestations`
    const tooLong = call(server, 'POST', url, { reason: 'SCAM', description: 'ã'.repeat(281) }, { 'idempotency-key': 'open-0001' })
    expect(tooLong.status).toBe(400)
    expect(code(tooLong)).toBe('DESCRIPTION_TOO_LONG')
    const fits = call(server, 'POST', url, { reason: 'SCAM', description: 'ã'.repeat(280) }, { 'idempotency-key': 'open-0002' })
    expect(fits.status).toBe(200)
  })
})

describe('Pix', () => {
  it('sends a Pix: balance down, statement and notifications updated, same key twice is one transfer', () => {
    const { server } = boot()
    const before = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    const unread = ok(server, 'GET', '/v1/notifications?unread=true&limit=1').unread_count
    expect(ok(server, 'GET', '/v1/pix/keys/maria%40outrobanco.example').owner.name).toBe('Maria Oliveira')
    const body = { key: 'maria@outrobanco.example', amount: '100.50', description: 'Teste' }
    const first = ok(server, 'POST', `/v1/accounts/${ACC}/pix/transfers`, body, { 'idempotency-key': 'k1' })
    const again = ok(server, 'POST', `/v1/accounts/${ACC}/pix/transfers`, body, { 'idempotency-key': 'k1' })
    expect(again.id).toBe(first.id)
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBeCloseTo(before - 100.5, 2)
    const top = ok(server, 'GET', `/v1/accounts/${ACC}/statement?limit=1`).items[0]
    expect(top).toMatchObject({ type: 'PIX_OUT', counterparty_name: 'Maria Oliveira', direction: 'DEBIT' })
    expect(ok(server, 'GET', '/v1/notifications?unread=true&limit=1').unread_count).toBe(unread + 1)
  })

  it('refuses what a real bank would', () => {
    const { server } = boot()
    expect(code(call(server, 'GET', '/v1/pix/keys/nobody%40nowhere.com'))).toBe('KEY_NOT_FOUND')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/pix/transfers`, { key: 'maria@outrobanco.example', amount: '999999.00' }))).toBe('INSUFFICIENT_FUNDS')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/pix/transfers`, { key: 'maria@outrobanco.example', amount: '5500.00' }))).toBe('LIMIT_EXCEEDED')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/pix/transfers`, { key: 'maria@outrobanco.example', amount: '0' }))).toBe('INVALID_AMOUNT')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/pix/keys`, { type: 'EMAIL', value: 'bruno@example.com' }))).toBe('KEY_TAKEN')
  })

  it('receives a Pix from another bank and returns part of it', () => {
    const { server } = boot()
    ok(server, 'POST', '/v1/sandbox/pix-in', { key: 'ana@example.com', amount: '40.00', payer_name: 'Empresa X Ltda' })
    const incoming = ok(server, 'GET', `/v1/accounts/${ACC}/pix/transfers?direction=incoming`).transfers[0]
    expect(incoming.amount.amount).toBe('40.00')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/pix/transfers/${incoming.id}/refunds`, { amount: '50.00' }))).toBe('REFUND_TOO_LARGE')
    ok(server, 'POST', `/v1/accounts/${ACC}/pix/transfers/${incoming.id}/refunds`, { amount: '15.00' })
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/pix/transfers?direction=incoming`).transfers[0].refunded.amount).toBe('15.00')
  })

  it('makes a QR code with a valid CRC, decodes it, and a one-time code pays once', () => {
    const { server } = boot()
    const { payload } = ok(server, 'POST', `/v1/accounts/${ACC}/pix/qr-codes`, { key: 'ana@example.com', amount: '25.00', one_time: true, expires_in_seconds: 3600 })
    expect(payload).toMatch(/^000201/)
    expect(payload).toContain('br.gov.bcb.pix')
    const decoded = ok(server, 'POST', '/v1/pix/qr-codes/decode', { payload })
    expect(decoded).toMatchObject({ amount: { amount: '25.00' }, one_time: true })
    expect(code(call(server, 'POST', '/v1/pix/qr-codes/decode', { payload: payload.slice(0, -1) + '0' }))).toBe('INVALID_REQUEST')
    ok(server, 'POST', `/v1/accounts/${ACC}/pix/qr-payments`, { payload })
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/pix/qr-payments`, { payload }))).toBe('QR_CODE_UNAVAILABLE')
  })

  it('pays the sample QR code of the café', () => {
    const { server } = boot()
    const before = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    const qr = ok(server, 'POST', '/v1/pix/qr-codes/decode', { payload: SAMPLE_QR })
    expect(qr.receiver.name).toBe('Café da Esquina Ltda')
    ok(server, 'POST', `/v1/accounts/${ACC}/pix/qr-payments`, { payload: SAMPLE_QR })
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBeCloseTo(before - 18.5, 2)
  })
})

describe('cards', () => {
  const buy = (server: DemoServer, card: { pan: string; cvv: string; month: number; year: number }, extra: Record<string, unknown> = {}) =>
    ok(server, 'POST', '/v1/sandbox/card-network/authorizations', {
      pan: card.pan, expiry_month: card.month, expiry_year: card.year, cvv: card.cvv, amount: '30.00', merchant_name: 'PADARIA TESTE', mcc: '5462', country: 'BR', channel: 'ONLINE', function: 'DEBIT', installments: 1, ...extra,
    })

  async function reveal(server: DemoServer, id: string) {
    const d = ok(server, 'POST', `/v1/accounts/${ACC}/cards/${id}/reveal`, undefined, { 'x-step-up-token': await stepUp(server) })
    return { pan: d.pan, cvv: d.cvv, month: d.expiry_month, year: d.expiry_year }
  }

  it('does not create a second authorization when a submission is retried', async () => {
    const { server } = boot()
    const card = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    const d = await reveal(server, card.id)
    const body = { pan: d.pan, expiry_month: d.month, expiry_year: d.year, cvv: d.cvv, amount: '30.00', merchant_name: 'PADARIA TESTE', mcc: '5462', country: 'BR', channel: 'ONLINE', function: 'DEBIT', installments: 1, network_reference: 'submission-key-1' }
    const headers = { 'idempotency-key': 'submission-key-1' }
    const first = ok<{ id: string; status: string }>(server, 'POST', '/v1/sandbox/card-network/authorizations', body, headers)
    const retry = ok<{ id: string; status: string }>(server, 'POST', '/v1/sandbox/card-network/authorizations', body, headers)

    expect(retry).toEqual(first)
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).pending)).toBe(30)
  })

  it('shows the number only after the password is confirmed', async () => {
    const { server } = boot()
    const virtual = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/cards/${virtual.id}/reveal`))).toBe('STEP_UP_REQUIRED')
    expect(code(call(server, 'POST', '/v1/auth/step-up', { password: 'nope' }))).toBe('INVALID_CREDENTIALS')
    const d = await reveal(server, virtual.id)
    expect(d.pan).toMatch(/^999999\d{10}$/)
    expect(d.pan.endsWith(virtual.last4)).toBe(true)
  })

  it('a debit purchase holds the money, clearing posts it to the statement and counts as spending', async () => {
    const { server } = boot()
    const virtual = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    const card = await reveal(server, virtual.id)
    const before = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    const auth = buy(server, card)
    expect(auth.status).toBe('APPROVED')
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).pending)).toBe(30)
    ok(server, 'POST', `/v1/sandbox/card-network/authorizations/${auth.id}/clear`, {})
    ok(server, 'POST', `/v1/sandbox/card-network/authorizations/${auth.id}/clear`, {})
    const b = ok(server, 'GET', `/v1/accounts/${ACC}/balance`)
    expect(num(b.available)).toBeCloseTo(before - 30, 2)
    expect(num(b.pending)).toBe(0)
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/statement?limit=1`).items[0].counterparty_name).toBe('PADARIA TESTE')
    const spent = ok(server, 'GET', `/v1/accounts/${ACC}/spending?month=2026-12`)
    expect(spent.merchants.some((m: { name: string }) => m.name === 'PADARIA TESTE')).toBe(true)
  })

  it('declines for the reasons the screen words', async () => {
    const { server } = boot()
    const virtual = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    const card = await reveal(server, virtual.id)
    expect(buy(server, { ...card, cvv: '000' })).toMatchObject({ status: 'DECLINED', reason: 'wrong CVV' })
    expect(buy(server, card, { country: 'US' })).toMatchObject({ reason: 'international purchases disabled' })
    expect(buy(server, card, { amount: '9999999.00' })).toMatchObject({ reason: 'INSUFFICIENT_FUNDS' })
    expect(buy(server, card, { function: 'CREDIT', amount: '5000.00' })).toMatchObject({ reason: 'INSUFFICIENT_LIMIT' })
    ok(server, 'PUT', `/v1/accounts/${ACC}/cards/${virtual.id}/controls`, { online: false, international: false, contactless: true })
    expect(buy(server, card)).toMatchObject({ reason: 'online purchases disabled' })
    ok(server, 'POST', `/v1/accounts/${ACC}/cards/${virtual.id}/block`, { reason: 'x' })
    expect(buy(server, card)).toMatchObject({ reason: 'card blocked' })
  })

  it('respects a monthly limit on the card', async () => {
    const { server } = boot()
    const virtual = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    const card = await reveal(server, virtual.id)
    const used = () => num(ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { id: string }) => c.id === virtual.id).monthly_limit.used)
    ok(server, 'PUT', `/v1/accounts/${ACC}/cards/${virtual.id}/monthly-limit`, { amount: '10000.00' })
    const start = used()
    ok(server, 'PUT', `/v1/accounts/${ACC}/cards/${virtual.id}/monthly-limit`, { amount: (start + 100).toFixed(2) })
    const a = buy(server, card, { amount: '80.00' })
    ok(server, 'POST', `/v1/sandbox/card-network/authorizations/${a.id}/clear`, {})
    expect(buy(server, card, { amount: '30.00' })).toMatchObject({ reason: 'card monthly limit' })
    expect(used()).toBeCloseTo(start + 80, 2)
    expect(code(call(server, 'PUT', `/v1/accounts/${ACC}/cards/${virtual.id}/monthly-limit`, { amount: '0.01' }))).toBe('LIMIT_BELOW_USED')
  })

  it('a temporary card works once', async () => {
    const { server } = boot()
    const temp = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'TEMPORARY')
    const card = await reveal(server, temp.id)
    expect(buy(server, card).status).toBe('APPROVED')
    expect(buy(server, card)).toMatchObject({ status: 'DECLINED', reason: 'temporary card already used' })
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { id: string }) => c.id === temp.id)).toMatchObject({ status: 'CANCELLED', status_reason: 'USED' })
  })

  it('a credit purchase in installments goes on the open invoice and takes the whole amount of the limit', async () => {
    const { server } = boot()
    const virtual = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    const card = await reveal(server, virtual.id)
    const before = ok(server, 'GET', `/v1/accounts/${ACC}/credit`)
    const a = buy(server, card, { function: 'CREDIT', amount: '600.00', installments: 6 })
    ok(server, 'POST', `/v1/sandbox/card-network/authorizations/${a.id}/clear`, {})
    const after = ok(server, 'GET', `/v1/accounts/${ACC}/credit`)
    expect(num(after.used) - num(before.used)).toBeCloseTo(600, 2)
    const open = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices`).invoices.find((i: { status: string }) => i.status === 'OPEN')
    const detail = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices/${open.id}`)
    expect(detail.items.some((i: { description: string; amount: { amount: string } }) => i.description === 'PADARIA TESTE (1/6)' && i.amount.amount === '100.00')).toBe(true)
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/installments`).plans).toHaveLength(2)
  })

  it('opens a dispute; "not recognized" blocks the card', async () => {
    const { server } = boot()
    const virtual = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    const card = await reveal(server, virtual.id)
    const a = buy(server, card)
    ok(server, 'POST', `/v1/sandbox/card-network/authorizations/${a.id}/clear`, {})
    const d = ok(server, 'POST', `/v1/accounts/${ACC}/cards/${virtual.id}/purchases/${a.id}/disputes`, { reason: 'NOT_RECOGNIZED', description: '' })
    expect(d.status).toBe('OPEN')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/cards/${virtual.id}/purchases/${a.id}/disputes`, { reason: 'NOT_RECOGNIZED' }))).toBe('DISPUTE_ALREADY_OPEN')
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { id: string }) => c.id === virtual.id)).toMatchObject({ status: 'BLOCKED', status_reason: 'FRAUD_SUSPECTED' })
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/cards/${virtual.id}/unblock`))).toBe('CARD_COMPROMISED')
  })
})

describe('credit', () => {
  it('pays the closed invoice from the account, then it is paid and the limit is free again', () => {
    const { server } = boot()
    const closed = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices`).invoices.find((i: { status: string }) => i.status === 'CLOSED')
    const before = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    const usedBefore = num(ok(server, 'GET', `/v1/accounts/${ACC}/credit`).used)
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/credit/invoices/${closed.id}/payments`, { amount: '999999.00' }))).toBe('PAYMENT_TOO_LARGE')
    ok(server, 'POST', `/v1/accounts/${ACC}/credit/invoices/${closed.id}/payments`, { amount: closed.remaining.amount })
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices/${closed.id}`).status).toBe('PAID')
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBeCloseTo(before - num(closed.remaining), 2)
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/credit`).used)).toBeCloseTo(usedBefore - num(closed.remaining), 2)
  })

  it('offers installment plans for a closed invoice and takes the first installment into the open one', () => {
    const { server } = boot()
    const closed = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices`).invoices.find((i: { status: string }) => i.status === 'CLOSED')
    const { quotes } = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices/${closed.id}/plans`)
    expect(quotes).toHaveLength(11)
    expect(num(quotes[0].total)).toBeGreaterThan(num(closed.remaining))
    ok(server, 'POST', `/v1/accounts/${ACC}/credit/invoices/${closed.id}/plans`, { installments: 3 })
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices/${closed.id}`).status).toBe('PAID')
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/installments`).plans.some((p: { installments: number }) => p.installments === 3)).toBe(true)
  })

  it('closing the open invoice (sandbox) opens the next one with the installments due; letting it fall due adds fine and interest', () => {
    const { server } = boot()
    ok(server, 'POST', `/v1/sandbox/accounts/${ACC}/credit/cycle`, { action: 'CLOSE' })
    const list = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices`).invoices
    expect(list.filter((i: { status: string }) => i.status === 'OPEN')).toHaveLength(1)
    expect(list.filter((i: { status: string }) => i.status === 'CLOSED')).toHaveLength(2)
    const next = list.find((i: { status: string }) => i.status === 'OPEN')
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices/${next.id}`).items.some((i: { description: string }) => i.description.startsWith('LOJA DE TV'))).toBe(true)
    ok(server, 'POST', `/v1/sandbox/accounts/${ACC}/credit/cycle`, { action: 'EXPIRE' })
    const overdue = ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices`).invoices.find((i: { status: string }) => i.status === 'OVERDUE')
    expect(overdue).toBeTruthy()
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit/invoices/${overdue.id}`).items.some((i: { kind: string }) => i.kind === 'FINE')).toBe(true)
    expect(ok(server, 'POST', `/v1/accounts/${ACC}/credit/limit`, { amount: '5000.00' }).reason).toBe('HAS_OVERDUE_INVOICE')
  })

  it('limit requests: lower and moderate increases are automatic, a big one waits for an analyst', () => {
    const { server } = boot()
    expect(ok(server, 'POST', `/v1/accounts/${ACC}/credit/limit`, { amount: '5000.00' }).status).toBe('APPROVED')
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/credit`).limit.amount).toBe('5000.00')
    expect(ok(server, 'POST', `/v1/accounts/${ACC}/credit/limit`, { amount: '50000.00' }).status).toBe('IN_REVIEW')
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/credit/limit`, { amount: '1000.00' }))).toBe('LIMIT_REQUEST_IN_REVIEW')
  })
})

describe('boletos', () => {
  it('issues, looks up and pays a boleto; the same one cannot be paid twice', () => {
    const { server } = boot()
    const issued = ok(server, 'POST', '/v1/sandbox/boletos', { amount: '120.00', due_date: '2026-12-10', payee_name: 'CIA PAULISTA DE ENERGIA' })
    expect(issued.formatted_line.replaceAll(/\D/g, '')).toHaveLength(47)
    const quote = ok(server, 'POST', '/v1/boletos/lookup', { line: issued.formatted_line })
    expect(quote.total.amount).toBe('120.00')
    const before = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    const paid = ok(server, 'POST', `/v1/accounts/${ACC}/boleto-payments`, { line: quote.line }, { 'idempotency-key': 'b1' })
    expect(paid.status).toBe('COMPLETED')
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBeCloseTo(before - 120, 2)
    expect(code(call(server, 'POST', '/v1/boletos/lookup', { line: quote.line }))).toBe('BOLETO_ALREADY_PAID')
    expect(code(call(server, 'POST', '/v1/boletos/lookup', { line: '123' }))).toBe('INVALID_BOLETO')
  })

  it('charges fine and interest for a late boleto, schedules and cancels, and shows a refused one', () => {
    const { server } = boot()
    const late = ok(server, 'POST', '/v1/sandbox/boletos', { amount: '100.00', due_date: '2026-11-24' })
    const quote = ok(server, 'POST', '/v1/boletos/lookup', { line: late.formatted_line })
    expect(quote.fine.amount).toBe('2.00')
    expect(num(quote.interest)).toBeGreaterThan(0)
    const future = ok(server, 'POST', '/v1/sandbox/boletos', { amount: '60.00', due_date: '2026-12-20' })
    const before = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    const sch = ok(server, 'POST', `/v1/accounts/${ACC}/boleto-payments`, { line: future.line, scheduled_for: '2026-12-15' })
    expect(sch.status).toBe('SCHEDULED')
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBe(before)
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/boleto-payments`, { line: future.line, scheduled_for: '2026-12-25' }))).toBe('BOLETO_ALREADY_PAID')
    call(server, 'DELETE', `/v1/accounts/${ACC}/boleto-payments/${sch.id}`)
    const refused = ok(server, 'POST', '/v1/sandbox/boletos', { amount: '10.00', due_date: '2026-12-10', behavior: 'REJECT' })
    expect(ok(server, 'POST', `/v1/accounts/${ACC}/boleto-payments`, { line: refused.line }).status).toBe('REJECTED')
  })
})

describe('savings', () => {
  it('moves money in and out of a box, yields, schedules, rounds up, and closing returns the balance', () => {
    const { server } = boot()
    const box = ok(server, 'POST', `/v1/accounts/${ACC}/savings`, { name: 'Viagem', goal: '2000.00' })
    const before = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    ok(server, 'POST', `/v1/accounts/${ACC}/savings/${box.id}/deposits`, { amount: '300.00' })
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBeCloseTo(before - 300, 2)
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/savings/${box.id}/withdrawals`, { amount: '301.00' }))).toBe('INSUFFICIENT_FUNDS')
    ok(server, 'POST', `/v1/sandbox/accounts/${ACC}/savings/${box.id}/yield`, { days: 30 })
    const detail = ok(server, 'GET', `/v1/accounts/${ACC}/savings/${box.id}`)
    expect(num(detail.yielded)).toBeGreaterThan(0)
    ok(server, 'PUT', `/v1/accounts/${ACC}/savings/${box.id}/schedule`, { amount: '50.00', day: 5 }, { 'idempotency-key': 'schedule-put-0001' })
    const runPath = `/v1/sandbox/accounts/${ACC}/savings/${box.id}/schedule/run`
    const runHeaders = { 'idempotency-key': 'schedule-run-0001' }
    call(server, 'POST', runPath, undefined, runHeaders)
    call(server, 'POST', runPath, undefined, runHeaders)
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/savings/${box.id}`).balance)).toBeCloseTo(num(detail.balance) + 50, 2)
    ok(server, 'PUT', `/v1/accounts/${ACC}/savings/${box.id}/round-up`, { enabled: true })
    const mid = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    ok(server, 'DELETE', `/v1/accounts/${ACC}/savings/${box.id}`)
    expect(num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBeGreaterThan(mid + 300)
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/savings`).boxes.some((b: { id: string }) => b.id === box.id)).toBe(false)
  })

  it('rounds debit purchases up into a box that asks for it', async () => {
    const { server } = boot()
    const box = ok(server, 'GET', `/v1/accounts/${ACC}/savings`).boxes[0]
    const virtual = ok(server, 'GET', `/v1/accounts/${ACC}/cards`).cards.find((c: { kind: string }) => c.kind === 'VIRTUAL')
    const d = ok(server, 'POST', `/v1/accounts/${ACC}/cards/${virtual.id}/reveal`, undefined, { 'x-step-up-token': await stepUp(server) })
    const a = ok(server, 'POST', '/v1/sandbox/card-network/authorizations', { pan: d.pan, expiry_month: d.expiry_month, expiry_year: d.expiry_year, cvv: d.cvv, amount: '12.30', merchant_name: 'CAFE', mcc: '5812', country: 'BR', channel: 'ONLINE', function: 'DEBIT' })
    ok(server, 'POST', `/v1/sandbox/card-network/authorizations/${a.id}/clear`, {})
    const moved = ok(server, 'GET', `/v1/accounts/${ACC}/savings/${box.id}`).movements[0]
    expect(moved).toMatchObject({ source: 'ROUND_UP', kind: 'DEPOSIT' })
    expect(moved.amount.amount).toBe('0.70')
  })
})

describe('budgets, notifications, settings', () => {
  it('budgets follow the month\'s spending', () => {
    const { server } = boot()
    ok(server, 'PUT', `/v1/accounts/${ACC}/budgets/LEISURE`, { amount: '100.00' })
    const b = ok(server, 'GET', `/v1/accounts/${ACC}/budgets?month=2026-10`).budgets.find((x: { category: string }) => x.category === 'LEISURE')
    expect(b.amount.amount).toBe('100.00')
    expect(b.spent.amount).toBe('56.00')
    expect(code(call(server, 'PUT', `/v1/accounts/${ACC}/budgets/NOPE`, { amount: '1.00' }))).toBe('INVALID_BUDGET')
    call(server, 'DELETE', `/v1/accounts/${ACC}/budgets/LEISURE`)
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/budgets`).budgets.some((x: { category: string }) => x.category === 'LEISURE')).toBe(false)
  })

  it('notifications can be read and the streamed ones arrive as they happen', () => {
    const { server } = boot()
    const seen: string[] = []
    const off = server.subscribe((n) => seen.push(n.title))
    ok(server, 'POST', '/v1/sandbox/pix-in', { key: 'ana@example.com', amount: '5.00' })
    expect(seen).toEqual(['Pix recebido'])
    off()
    ok(server, 'POST', '/v1/notifications/read', {})
    expect(ok(server, 'GET', '/v1/notifications?unread=true&limit=1').unread_count).toBe(0)
  })

  it('statement filters and search, receipts, public check and CSV', () => {
    const { server } = boot()
    const credits = ok(server, 'GET', `/v1/accounts/${ACC}/statement?direction=CREDIT&limit=100`).items
    expect(credits.every((i: { direction: string }) => i.direction === 'CREDIT')).toBe(true)
    const found = ok(server, 'GET', `/v1/accounts/${ACC}/statement?q=energia&limit=100`).items
    expect(found.length).toBeGreaterThan(2)
    const receipt = ok(server, 'GET', `/v1/accounts/${ACC}/statement/${found[0].id}/receipt`)
    expect(receipt.holder_name).toBe('Ana Souza')
    const pub = ok(server, 'GET', `/v1/receipts/${receipt.authentication_code}`)
    expect(pub.holder_name).toBe('Ana S.')
    expect(code(call(server, 'GET', '/v1/receipts/NOPE'))).toBe('RECEIPT_NOT_FOUND')
    const csv = server.handle({ method: 'GET', url: `/v1/accounts/${ACC}/statement.csv?from=2026-11-01&to=2026-12-31`, headers: { authorization: 'Bearer demo-access-x' } })
    expect(csv.text).toContain('data,tipo,descricao')
  })

  it('two-step verification: the demo code turns it on, sign-in then asks for it', () => {
    const { server } = boot()
    expect(code(call(server, 'POST', '/v1/auth/mfa/totp/confirm', { code: '000000' }))).toBe('INVALID_MFA_CODE')
    ok(server, 'POST', '/v1/auth/mfa/totp/confirm', { code: '123456' })
    const login = (totp?: string) => server.handle({ method: 'POST', url: '/v1/auth/login', body: { email: 'ana@example.com', password: 'demo1234', totp_code: totp } })
    expect(login().status).toBe(401)
    expect(code(login())).toBe('MFA_REQUIRED')
    expect(login('123456').status).toBe(200)
  })

  it('limits, sessions and what is switched off in the demo', () => {
    const { server } = boot()
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/limits`).limits.per_transaction).toBe('5000.00')
    ok(server, 'PUT', `/v1/accounts/${ACC}/limits`, { per_transaction: '100.00', daily: '200.00', nightly: '50.00' })
    expect(code(call(server, 'POST', `/v1/accounts/${ACC}/pix/transfers`, { key: 'maria@outrobanco.example', amount: '150.00' }))).toBe('LIMIT_EXCEEDED')
    const sessions = ok(server, 'GET', '/v1/me/sessions').sessions
    expect(sessions.filter((s: { current: boolean }) => s.current)).toHaveLength(1)
    ok(server, 'POST', '/v1/me/sessions/end-others')
    expect(ok(server, 'GET', '/v1/me/sessions').sessions).toHaveLength(1)
    expect(call(server, 'POST', `/v1/accounts/${ACC}/close`, { reason: '' }).status).toBe(400)
    expect(call(server, 'POST', '/v1/auth/register', {}, {}).status).toBe(400)
  })
})

describe('state', () => {
  it('survives a reload (same storage) and starts over on reset', () => {
    const { server, mem } = boot()
    ok(server, 'POST', '/v1/sandbox/pix-in', { key: 'ana@example.com', amount: '77.00' })
    const after = num(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available)
    const again = boot(mem).server
    expect(num(ok(again, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBe(after)
    again.reset()
    expect(num(ok(again, 'GET', `/v1/accounts/${ACC}/balance`).available)).toBe(after - 77)
    expect(JSON.parse(mem.get('db.demo.state')!).v).toBe(1)
  })

  it('works with no storage at all (private mode)', () => {
    const server = createServer({ now: () => NOW })
    expect(ok(server, 'GET', `/v1/accounts/${ACC}/balance`).available.amount).toMatch(/^\d+\.\d{2}$/)
  })

  it('has no network: nothing in the demo calls fetch or XMLHttpRequest', async () => {
    const seen: string[] = []
    const realFetch = globalThis.fetch
    globalThis.fetch = (async (...a: unknown[]) => { seen.push(String(a[0])); throw new Error('no network') }) as typeof fetch
    try {
      const { server } = boot()
      ok(server, 'GET', `/v1/accounts/${ACC}/balance`)
      ok(server, 'POST', '/v1/sandbox/pix-in', { key: 'ana@example.com', amount: '1.00' })
    } finally {
      globalThis.fetch = realFetch
    }
    expect(seen).toEqual([])
  })
})

describe('savings schedule idempotency', () => {
  const setup = () => {
    const { server } = boot()
    const box = ok(server, 'POST', `/v1/accounts/${ACC}/savings`, { name: 'Viagem', goal: '2000.00' })
    return { server, url: `/v1/accounts/${ACC}/savings/${box.id}/schedule` }
  }

  it('refuses the schedule without an Idempotency-Key', () => {
    const { server, url } = setup()
    const r = call(server, 'PUT', url, { amount: '50.00', day: 5 })
    expect(r.status).toBe(400)
    expect(code(r)).toBe('IDEMPOTENCY_KEY_REQUIRED')
  })

  it('replays the same key and body as the same schedule, and refuses other data with 409', () => {
    const { server, url } = setup()
    const h = { 'idempotency-key': 'schedule-key-0001' }
    const first = ok(server, 'PUT', url, { amount: '50.00', day: 5 }, h)
    const again = ok(server, 'PUT', url, { amount: '50.00', day: 5 }, h)
    expect(again).toEqual(first)
    const other = call(server, 'PUT', url, { amount: '70.00', day: 5 }, h)
    expect(other.status).toBe(409)
    expect(code(other)).toBe('IDEMPOTENCY_CONFLICT')
    expect(code(call(server, 'PUT', url, { amount: '50.00', day: 6 }, h))).toBe('IDEMPOTENCY_CONFLICT')
    // A new key may change it.
    const changed = ok<any>(server, 'PUT', url, { amount: '70.00', day: 5 }, { 'idempotency-key': 'schedule-key-0002' })
    expect(num(changed.schedule.amount)).toBe(70)
  })
})
