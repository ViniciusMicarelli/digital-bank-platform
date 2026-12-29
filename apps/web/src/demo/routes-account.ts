// Sign-in, profile, statement, receipts, spending, budgets, notifications and settings.
import { spendingCategories, type FeedItem, type Receipt, type SpendingCategory, type SpendingSummary } from '@bank/core'
import {
  DEMO_CODE, DEMO_EMAIL, DEMO_PASSWORD, Reply, authCode, brtMonth, cents, dayMs, dec, fail, money, positive, reject, addMonths,
  type Ctx, type Route, type Tx,
} from './core'

const feedItem = (t: Tx): FeedItem => ({
  id: t.id, type: t.type, direction: t.direction, amount: money(t.cents), counterparty_name: t.counterparty, description: t.description,
  occurred_at: t.at, ...(t.e2e ? { end_to_end_id: t.e2e } : {}),
})

const receipt = (c: Ctx, t: Tx): Receipt => ({
  item: feedItem(t), holder_name: c.s.profile.full_name, branch: c.s.account.branch, number: c.s.account.number,
  counterparty_branch: t.cpNumber ? t.cpBranch : '', counterparty_number: t.cpNumber, authentication_code: authCode(t.id),
})

/** "Ana Souza" → "Ana S.": the public check page shows abbreviated names. */
const abbreviate = (name: string) => {
  const p = name.split(' ').filter(Boolean)
  return p.length < 2 ? name : `${p[0]} ${p.at(-1)![0]}.`
}

const tokens = (c: Ctx) => ({ access_token: `demo-access-${c.uid('t')}`, refresh_token: 'demo-refresh' })

const monthSpent = (c: Ctx, month: string, category?: string) =>
  c.s.spend.filter((e) => brtMonth(Date.parse(e.at)) === month && (!category || category === 'TOTAL' || e.category === category))
    .reduce((a, e) => a + e.cents, 0)

const budgetCategories = new Set<string>(['TOTAL', ...Object.keys(spendingCategories)])

export const accountRoutes: Route[] = [
  // ---- auth (the demo has no real password: the one-click sign-in sends the demo credentials)
  ['POST', '/v1/auth/login', (c, r) => {
    const { email, password } = r.body
    if (String(email ?? '').trim().toLowerCase() !== DEMO_EMAIL || password !== DEMO_PASSWORD) fail(401, 'INVALID_CREDENTIALS')
    if (c.s.totp && r.body.totp_code !== DEMO_CODE) fail(401, 'MFA_REQUIRED')
    return tokens(c)
  }],
  ['POST', '/v1/auth/refresh', (c, r) => (r.body.refresh_token === 'demo-refresh' ? tokens(c) : fail(401, 'UNAUTHENTICATED'))],
  ['POST', '/v1/auth/logout', () => new Reply(204)],
  ['POST', '/v1/auth/register', () => reject('O cadastro está desligado na demonstração. Use o botão "Entrar na demonstração".')],
  ['POST', '/v1/auth/step-up', (c, r) => {
    if (r.body.password !== DEMO_PASSWORD) fail(401, 'INVALID_CREDENTIALS')
    if (c.s.totp && r.body.totp_code !== DEMO_CODE) fail(401, 'MFA_REQUIRED')
    return { step_up_token: `demo-stepup-${c.uid('s')}` }
  }],
  ['POST', '/v1/auth/mfa/totp', () => ({ secret: 'DEMOSECRETDEMOSECRET', otpauth_uri: 'otpauth://totp/Digital%20Bank%20Demo:ana%40example.com?secret=DEMOSECRETDEMOSECRET&issuer=Digital%20Bank%20Demo' })],
  ['POST', '/v1/auth/mfa/totp/confirm', (c, r) => {
    if (r.body.code !== DEMO_CODE) fail(400, 'INVALID_MFA_CODE')
    c.s.totp = true
    c.save()
    return new Reply(204)
  }],

  // ---- who I am
  ['GET', '/v1/me', (c) => ({ customer_id: c.s.customerId, role: 'CUSTOMER', mfa: c.s.totp })],
  ['GET', '/v1/me/profile', (c) => ({
    full_name: c.s.profile.full_name, cpf: c.s.profile.cpf, birth_date: c.s.profile.birth_date, phone: c.s.profile.phone,
    kyc_status: 'APPROVED', kyc_reason: '', address: c.s.profile.address,
  })],
  ['PUT', '/v1/me/profile', () => reject('Os dados cadastrais não mudam na demonstração.')],
  ['GET', '/v1/accounts', (c) => ({ accounts: [account(c)] })],
  ['GET', '/v1/accounts/:id', (c) => account(c)],
  ['GET', '/v1/accounts/:id/balance', (c) => ({ available: money(c.availableCents()), posted: money(c.postedCents()), pending: money(c.pendingCents()) })],
  ['GET', '/v1/accounts/:id/limits', (c) => {
    const used = c.usedLimits()
    const l = c.s.limits
    return { limits: { per_transaction: dec(l.per_transaction), daily: dec(l.daily), nightly: dec(l.nightly) }, used: { daily: dec(used.daily), nightly: dec(used.nightly) } }
  }],
  ['PUT', '/v1/accounts/:id/limits', (c, r) => {
    const next = { per_transaction: positive(r.body.per_transaction), daily: positive(r.body.daily), nightly: positive(r.body.nightly) }
    if (next.per_transaction > 2_000_000 || next.daily > 5_000_000 || next.nightly > 2_000_000) reject('Na demonstração os limites vão até R$ 50.000,00 por dia.')
    c.s.limits = next
    c.save()
    return new Reply(204)
  }],
  ['GET', '/v1/accounts/me/closure-eligibility', (c) => {
    const blockers: { code: string; amount?: ReturnType<typeof money>; count?: number }[] = []
    if (c.availableCents() > 0) blockers.push({ code: 'BALANCE', amount: money(c.availableCents()) })
    const boxes = c.s.boxes.filter((b) => b.status === 'ACTIVE' && b.movements.reduce((a, m) => a + (m.kind === 'WITHDRAWAL' ? -m.cents : m.cents), 0) > 0)
    if (boxes.length) blockers.push({ code: 'SAVINGS', count: boxes.length })
    return { account_id: c.s.account.id, status: 'ACTIVE', can_close: blockers.length === 0, blockers,
      will_cancel: { pix_schedules: 0, boleto_schedules: c.s.boletoPayments.filter((p) => p.status === 'SCHEDULED').length, pix_automatico: 0, empty_savings_boxes: 0 } }
  }],
  ['POST', '/v1/accounts/me/close', () => reject('Encerrar a conta está desligado na demonstração.')],
  ['GET', '/v1/accounts/:id/closure', (c) => {
    const blockers: { code: string; amount?: ReturnType<typeof money>; count?: number }[] = []
    if (c.availableCents() > 0) blockers.push({ code: 'BALANCE', amount: money(c.availableCents()) })
    const boxes = c.s.boxes.filter((b) => b.status === 'ACTIVE' && b.movements.reduce((a, m) => a + (m.kind === 'WITHDRAWAL' ? -m.cents : m.cents), 0) > 0)
    if (boxes.length) blockers.push({ code: 'SAVINGS', count: boxes.length })
    return { account_id: c.s.account.id, status: 'ACTIVE', can_close: blockers.length === 0, blockers,
      will_cancel: { pix_schedules: 0, boleto_schedules: c.s.boletoPayments.filter((p) => p.status === 'SCHEDULED').length, pix_automatico: 0, empty_savings_boxes: 0 } }
  }],
  ['POST', '/v1/accounts/:id/close', () => reject('Encerrar a conta está desligado na demonstração.')],

  // ---- statement and receipts
  ['GET', '/v1/accounts/:id/statement', (c, r) => {
    const limit = Math.min(Number(r.query.get('limit') ?? 20) || 20, 100)
    const direction = r.query.get('direction')
    const q = (r.query.get('q') ?? '').trim().toLowerCase()
    const offset = Number(r.query.get('cursor') ?? 0) || 0
    const all = [...c.s.ledger]
      .sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : b.id.localeCompare(a.id)))
      .filter((t) => (!direction || t.direction === direction) && (!q || `${t.counterparty} ${t.description}`.toLowerCase().includes(q)))
    const page = all.slice(offset, offset + limit)
    return { items: page.map(feedItem), next_cursor: offset + limit < all.length ? String(offset + limit) : '' }
  }],
  ['GET', '/v1/accounts/:id/statement.csv', (c, r) => {
    const from = r.query.get('from') ?? '0000-00-00'
    const to = r.query.get('to') ?? '9999-99-99'
    const rows = [...c.s.ledger].sort((a, b) => (a.at < b.at ? -1 : 1)).filter((t) => t.at.slice(0, 10) >= from && t.at.slice(0, 10) <= to)
    const esc = (v: string) => `"${v.replaceAll('"', '""')}"`
    const csv = ['data,tipo,descricao,contraparte,valor', ...rows.map((t) => [t.at, t.type, esc(t.description), esc(t.counterparty), (t.direction === 'DEBIT' ? '-' : '') + dec(t.cents)].join(','))].join('\n')
    return new Reply(200, undefined, csv)
  }],
  ['GET', '/v1/accounts/:id/statement/:item/receipt', (c, r) => {
    const t = c.s.ledger.find((x) => x.id === r.params.item)
    return t ? receipt(c, t) : fail(404, 'NOT_FOUND')
  }],
  ['GET', '/v1/receipts/:code', (c, r) => {
    const t = c.s.ledger.find((x) => authCode(x.id) === r.params.code.toUpperCase())
    if (!t) return fail(404, 'RECEIPT_NOT_FOUND')
    const full = receipt(c, t)
    return { ...full, holder_name: abbreviate(full.holder_name), item: { ...full.item, counterparty_name: abbreviate(full.item.counterparty_name) }, number: '', counterparty_number: '' }
  }],

  // ---- spending and budgets
  ['GET', '/v1/accounts/:id/spending', (c, r) => {
    const month = r.query.get('month') ?? brtMonth(c.now())
    const entries = c.s.spend.filter((e) => brtMonth(Date.parse(e.at)) === month)
    const byCat = new Map<SpendingCategory, { amount: number; count: number }>()
    const byMerchant = new Map<string, { category: SpendingCategory; amount: number; count: number }>()
    for (const e of entries) {
      const cat = byCat.get(e.category) ?? { amount: 0, count: 0 }
      cat.amount += e.cents
      cat.count += e.cents > 0 ? 1 : 0
      byCat.set(e.category, cat)
      const mer = byMerchant.get(e.merchant) ?? { category: e.category, amount: 0, count: 0 }
      mer.amount += e.cents
      mer.count += e.cents > 0 ? 1 : 0
      byMerchant.set(e.merchant, mer)
    }
    const previous = addMonths(`${month}-01`, -1).slice(0, 7)
    const summary: SpendingSummary = {
      month,
      total: money(monthSpent(c, month)),
      previous_total: money(monthSpent(c, previous)),
      categories: [...byCat].filter(([, v]) => v.amount > 0).sort((a, b) => b[1].amount - a[1].amount).map(([category, v]) => ({ category, amount: money(v.amount), count: v.count })),
      merchants: [...byMerchant].filter(([, v]) => v.amount > 0).sort((a, b) => b[1].amount - a[1].amount).slice(0, 6).map(([name, v]) => ({ name, category: v.category, amount: money(v.amount), count: v.count })),
    }
    return summary
  }],
  ['GET', '/v1/accounts/:id/budgets', (c, r) => {
    const month = r.query.get('month') ?? brtMonth(c.now())
    return { budgets: c.s.budgets.map((b) => ({ category: b.category, amount: money(b.cents), spent: money(Math.max(0, monthSpent(c, month, b.category))) })) }
  }],
  ['PUT', '/v1/accounts/:id/budgets/:category', (c, r) => {
    const category = r.params.category
    if (!budgetCategories.has(category)) fail(400, 'INVALID_BUDGET')
    let amount = 0
    try { amount = cents(r.body.amount) } catch { fail(400, 'INVALID_BUDGET') }
    if (amount <= 0) fail(400, 'INVALID_BUDGET')
    const existing = c.s.budgets.find((b) => b.category === category)
    if (existing) existing.cents = amount
    else c.s.budgets.push({ category, cents: amount })
    c.save()
    return new Reply(204)
  }],
  ['DELETE', '/v1/accounts/:id/budgets/:category', (c, r) => {
    c.s.budgets = c.s.budgets.filter((b) => b.category !== r.params.category)
    c.save()
    return new Reply(204)
  }],

  // ---- notifications
  ['GET', '/v1/notifications', (c, r) => {
    const limit = Math.min(Number(r.query.get('limit') ?? 50) || 50, 200)
    const unreadOnly = r.query.get('unread') === 'true'
    const list = c.s.notifications.filter((n) => !unreadOnly || !n.read)
    return { notifications: list.slice(0, limit), unread_count: c.s.notifications.filter((n) => !n.read).length }
  }],
  ['POST', '/v1/notifications/read', (c) => {
    for (const n of c.s.notifications) n.read = true
    c.save()
    return new Reply(204)
  }],
  ['GET', '/v1/notifications/preferences', (c) => c.s.prefs],
  ['PUT', '/v1/notifications/preferences', (c, r) => {
    c.s.prefs = { push: !!r.body.push, email: !!r.body.email }
    c.save()
    return new Reply(204)
  }],

  // ---- settings
  ['GET', '/v1/me/sessions', (c) => ({ sessions: c.s.sessions.map((s, i) => ({ ...s, current: i === 0 })) })],
  ['DELETE', '/v1/me/sessions/:id', (c, r) => {
    if (c.s.sessions[0]?.id === r.params.id) fail(400, 'SESSION_UNKNOWN')
    c.s.sessions = c.s.sessions.filter((s) => s.id !== r.params.id)
    c.save()
    return new Reply(204)
  }],
  ['POST', '/v1/me/sessions/end-others', (c) => {
    c.s.sessions = c.s.sessions.slice(0, 1)
    c.save()
    return new Reply(204)
  }],
  ['POST', '/v1/me/data-export', (c) => ({
    exported_at: c.iso(), note: 'Dados fictícios da demonstração.', profile: c.s.profile, account: c.s.account, keys: c.s.keys,
    cards: c.s.cards.map((k) => ({ id: k.id, kind: k.kind, last4: k.last4, status: k.status })), statement: c.s.ledger,
  })],
  ['GET', '/v1/accounts/:id/tax-report', (c, r) => {
    const year = Number(r.query.get('year')) || new Date(c.now()).getUTCFullYear() - 1
    const end = dayMs(`${year}-12-31`) + 86_400_000
    const start = dayMs(`${year}-01-01`)
    const checking = (until: number) => c.s.ledger.filter((t) => Date.parse(t.at) < until).reduce((a, t) => a + (t.direction === 'CREDIT' ? t.cents : -t.cents), 0)
    const boxBalance = (b: (typeof c.s.boxes)[number], until: number) => b.movements.filter((m) => Date.parse(m.at) < until).reduce((a, m) => a + (m.kind === 'WITHDRAWAL' ? -m.cents : m.cents), 0)
    const boxes = c.s.boxes.map((b) => ({
      name: b.name, status: b.status, balance_start: money(boxBalance(b, start)), balance_end: money(boxBalance(b, end)),
      yielded: money(b.movements.filter((m) => m.kind === 'YIELD' && Date.parse(m.at) >= start && Date.parse(m.at) < end).reduce((a, m) => a + m.cents, 0)),
    }))
    const sum = (f: (b: (typeof boxes)[number]) => { amount: string }) => boxes.reduce((a, b) => a + cents(f(b).amount), 0)
    return {
      year, complete: end <= c.now(), generated_at: c.iso(), holder: { name: c.s.profile.full_name, document: c.s.profile.cpf },
      account: { branch: c.s.account.branch, number: c.s.account.number },
      checking: { balance_start: money(Math.max(0, checking(start))), balance_end: money(Math.max(0, checking(end))) },
      savings: { boxes, balance_start: money(sum((b) => b.balance_start)), balance_end: money(sum((b) => b.balance_end)), yielded: money(sum((b) => b.yielded)) },
    }
  }],
]

function account(c: Ctx) {
  return { id: c.s.account.id, holder_name: c.s.profile.full_name, branch: c.s.account.branch, number: c.s.account.number, status: 'ACTIVE', opened_at: c.s.account.openedAt }
}
