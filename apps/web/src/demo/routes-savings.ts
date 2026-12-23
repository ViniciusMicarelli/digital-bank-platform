// Savings boxes (caixinhas): deposits, withdrawals, a monthly deposit, round-ups and daily yield.
import type { SavingsBox, SavingsMovement } from '@bank/core'
import { Reply, addMonths, dec, fail, money, positive, reject, type BoxRec, type Ctx, type Route } from './core'

export const boxBalance = (b: BoxRec) => b.movements.reduce((a, m) => a + (m.kind === 'WITHDRAWAL' ? -m.cents : m.cents), 0)
const boxYield = (b: BoxRec) => b.movements.filter((m) => m.kind === 'YIELD').reduce((a, m) => a + m.cents, 0)

const movementView = (m: BoxRec['movements'][number]): SavingsMovement => ({
  id: m.id, kind: m.kind, source: m.source, amount: money(m.cents), status: 'COMPLETED', failure_reason: '', created_at: m.at,
})

const view = (b: BoxRec, detail = false): SavingsBox => ({
  id: b.id, name: b.name, ...(b.goalCents ? { goal: money(b.goalCents) } : {}), balance: money(boxBalance(b)), yielded: money(boxYield(b)), status: b.status,
  created_at: b.at, annual_rate_bp: b.rateBp, round_up: b.roundUp,
  ...(b.schedule ? { schedule: { amount: money(b.schedule.cents), day: b.schedule.day, next_run: b.schedule.nextRun, last_failure: b.schedule.lastFailure } } : {}),
  ...(detail ? { movements: [...b.movements].sort((a, z) => (a.at < z.at ? 1 : -1)).map(movementView) } : {}),
})

const find = (c: Ctx, id: string) => c.s.boxes.find((b) => b.id === id) ?? fail(404, 'NOT_FOUND')
const active = (c: Ctx, id: string) => {
  const b = find(c, id)
  if (b.status === 'CLOSED') fail(409, 'BOX_CLOSED')
  return b
}

export function depositToBox(c: Ctx, b: BoxRec, cents: number, source: '' | 'ROUND_UP' | 'SCHEDULE') {
  c.assertCanSpend(cents)
  c.post({ type: 'SAVINGS_DEPOSIT', direction: 'DEBIT', cents, counterparty: b.name, description: source === 'ROUND_UP' ? 'Arredondamento' : source === 'SCHEDULE' ? 'Depósito programado' : 'Caixinha' })
  const m = { id: c.uid('mov'), kind: 'DEPOSIT' as const, source, cents, at: c.iso() }
  b.movements.push(m)
  return m
}

export function withdrawFromBox(c: Ctx, b: BoxRec, cents: number) {
  if (cents > boxBalance(b)) fail(422, 'INSUFFICIENT_FUNDS')
  c.post({ type: 'SAVINGS_WITHDRAWAL', direction: 'CREDIT', cents, counterparty: b.name, description: 'Resgate da caixinha' })
  const m = { id: c.uid('mov'), kind: 'WITHDRAWAL' as const, source: '' as const, cents, at: c.iso() }
  b.movements.push(m)
  return m
}

export function createBox(c: Ctx, name: string, goalCents: number | null): BoxRec {
  if (c.s.boxes.filter((b) => b.status === 'ACTIVE').length >= 20) fail(409, 'TOO_MANY_BOXES')
  const box: BoxRec = { id: c.uid('box'), name: name.trim().slice(0, 40), goalCents, status: 'ACTIVE', at: c.iso(), rateBp: 1050, roundUp: false, schedule: null, movements: [] }
  c.s.boxes.push(box)
  return box
}

export function yieldDays(c: Ctx, b: BoxRec, days: number) {
  const balance = boxBalance(b)
  if (balance <= 0) fail(422, 'NOTHING_TO_YIELD')
  const earned = Math.floor(balance * ((1 + b.rateBp / 10_000) ** (days / 365) - 1))
  if (earned > 0) b.movements.push({ id: c.uid('mov'), kind: 'YIELD', source: '', cents: earned, at: c.iso() })
}

/** Day of the month on or after today (next month when today is past it). */
function nextRun(c: Ctx, day: number) {
  const today = c.today()
  const here = addMonths(today, 0, day)
  return here > today ? here : addMonths(today, 1, day)
}

const goal = (v: unknown) => {
  const s = String(v ?? '')
  return s ? positive(s) : null
}

export const savingsRoutes: Route[] = [
  ['GET', '/v1/accounts/:id/savings', (c) => {
    const boxes = c.s.boxes.filter((b) => b.status === 'ACTIVE')
    return { boxes: boxes.map((b) => view(b)), total: money(boxes.reduce((a, b) => a + boxBalance(b), 0)), yielded: money(boxes.reduce((a, b) => a + boxYield(b), 0)) }
  }],
  ['POST', '/v1/accounts/:id/savings', (c, r) => c.once(r.headers['idempotency-key'], () => {
    if (!String(r.body.name ?? '').trim()) reject('Dê um nome para a caixinha.')
    const box = createBox(c, String(r.body.name), goal(r.body.goal))
    c.save()
    return view(box, true)
  })],
  ['GET', '/v1/accounts/:id/savings/:bid', (c, r) => view(find(c, r.params.bid), true)],
  ['PUT', '/v1/accounts/:id/savings/:bid', (c, r) => {
    const b = active(c, r.params.bid)
    if (!String(r.body.name ?? '').trim()) reject('Dê um nome para a caixinha.')
    b.name = String(r.body.name).trim().slice(0, 40)
    b.goalCents = goal(r.body.goal)
    c.save()
    return view(b, true)
  }],
  ['DELETE', '/v1/accounts/:id/savings/:bid', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const b = active(c, r.params.bid)
    const balance = boxBalance(b)
    if (balance > 0) withdrawFromBox(c, b, balance)
    b.status = 'CLOSED'
    b.schedule = null
    c.save()
    return new Reply(204)
  })],
  ['POST', '/v1/accounts/:id/savings/:bid/deposits', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const b = active(c, r.params.bid)
    const m = depositToBox(c, b, positive(r.body.amount), '')
    c.notify('ACCOUNT', 'Dinheiro guardado', `${dec(m.cents).replace('.', ',')} reais foram para a caixinha ${b.name}.`)
    c.save()
    return { movement: movementView(m) }
  })],
  ['POST', '/v1/accounts/:id/savings/:bid/withdrawals', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const b = active(c, r.params.bid)
    const m = withdrawFromBox(c, b, positive(r.body.amount))
    c.save()
    return { movement: movementView(m) }
  })],
  ['PUT', '/v1/accounts/:id/savings/:bid/schedule', (c, r) => {
    const key = r.headers['idempotency-key']
    if (!key) fail(400, 'IDEMPOTENCY_KEY_REQUIRED')
    const b = active(c, r.params.bid)
    const day = Number(r.body.day)
    if (!Number.isInteger(day) || day < 1 || day > 28) reject('Escolha um dia entre 1 e 28.')
    const cents = positive(r.body.amount)
    // Same key and same body: the same box, once. Same key, other body: 409.
    return c.once(key, () => {
      b.schedule = { cents, day, nextRun: nextRun(c, day), lastFailure: '' }
      c.save()
      return view(b, true)
    }, `${b.id}:${cents}:${day}`)
  }],

  ['DELETE', '/v1/accounts/:id/savings/:bid/schedule', (c, r) => {
    const b = active(c, r.params.bid)
    if (!b.schedule) fail(404, 'NO_SCHEDULE')
    b.schedule = null
    c.save()
    return view(b, true)
  }],
  ['PUT', '/v1/accounts/:id/savings/:bid/round-up', (c, r) => {
    active(c, r.params.bid).roundUp = !!r.body.enabled
    c.save()
    return new Reply(204)
  }],
  // ---- sandbox: skip the calendar
  ['POST', '/v1/sandbox/accounts/:id/savings/:bid/schedule/run', (c, r) => c.once(r.headers['idempotency-key'], () => {
    const b = active(c, r.params.bid)
    if (!b.schedule) fail(404, 'NO_SCHEDULE')
    try {
      depositToBox(c, b, b.schedule!.cents, 'SCHEDULE')
      b.schedule!.lastFailure = ''
      c.notify('ACCOUNT', 'Depósito programado', `${dec(b.schedule!.cents).replace('.', ',')} reais foram para a caixinha ${b.name}.`)
    } catch {
      b.schedule!.lastFailure = 'INSUFFICIENT_FUNDS'
    }
    b.schedule!.nextRun = addMonths(b.schedule!.nextRun, 1, b.schedule!.day)
    c.save()
    return new Reply(204)
  })],
  ['POST', '/v1/sandbox/accounts/:id/savings/:bid/yield', (c, r) => {
    yieldDays(c, active(c, r.params.bid), Math.max(1, Math.min(365, Number(r.body.days) || 30)))
    c.save()
    return new Reply(204)
  }],
]
