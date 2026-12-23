// Ana Souza, the customer of `make seed`, with two months of history in every feature. The history is
// played through the same operations the app uses, with the clock set to each moment, so balances, invoices
// and the statement agree with each other.
import { Ctx, addDays, addMonths, brtDay, dayMs, type BoxRec, type State } from './core'
import { OWN_CPF, receivePix, sendPix, directory } from './routes-pix'
import { authorize, clear, issueCard, openDispute, refundPurchase } from './routes-cards'
import { figures, payInvoice, refresh as refreshCredit } from './routes-credit'
import { createBox, depositToBox, yieldDays } from './routes-savings'
import { formatLine, issueBoleto } from './routes-boletos'

export const STATE_KEY = 'db.demo.state'

export function emptyState(now: number): State {
  const opened = new Date(now - 70 * 86_400_000).toISOString()
  return {
    v: 1, seq: 100, customerId: 'cus_demo_ana', email: 'ana@example.com',
    profile: {
      full_name: 'Ana Souza', cpf: '***.982.247-**', birth_date: '1990-05-20', phone: '+55 11 91234-5678',
      address: { postal_code: '01310-100', street: 'Av. Paulista', number: '1000', complement: 'apto 52', district: 'Bela Vista', city: 'São Paulo', state: 'SP' },
    },
    account: { id: 'acc_demo_ana', number: '48217-3', branch: '0001', openedAt: opened },
    limits: { per_transaction: 500_000, daily: 1_000_000, nightly: 100_000 },
    ledger: [], spend: [], keys: [], contacts: [], transfers: [], qrs: [], cards: [], purchases: [], tokens: {}, credit: null, invoices: [], plans: [],
    limitRequests: [], boletos: [], boletoPayments: [], boxes: [], budgets: [], notifications: [], prefs: { push: true, email: false },
    sessions: [], totp: false, idempotency: {},
  }
}

type Event =
  | ['in', string, number, string]
  | ['out', string, number, string]
  | ['debit' | 'credit', string, number, number, number?]
  | ['boleto', string, number]
  | ['pay-closed']
  | ['deposit', number]
  | ['limit']
  | ['box']
  | ['refund' | 'dispute', string]

/** [days ago, hour, what]. Ascending in time. */
const timeline: [number, number, Event][] = [
  [62, 9, ['in', 'Empresa X Ltda', 5000, 'Pagamento de serviços']],
  [61, 7, ['limit']],
  [61, 10, ['debit', 'PADARIA SAO JOSE', 23.9, 5462]],
  [61, 19, ['debit', 'SUPERMERCADO BOM PRECO', 287.45, 5411]],
  [60, 11, ['boleto', 'CIA PAULISTA DE ENERGIA', 189.9]],
  [59, 8, ['out', 'bruno@example.com', 1200, 'Aluguel']],
  [58, 13, ['debit', 'RESTAURANTE SABOR CASEIRO', 92, 5812]],
  [58, 21, ['credit', 'STREAMING PLUS', 54.9, 4899, 1]],
  [56, 9, ['debit', 'UBER *TRIP', 27.4, 4121]],
  [55, 15, ['credit', 'MUSICA PREMIUM', 21.9, 4899, 1]],
  [54, 12, ['debit', 'FARMACIA POPULAR', 74.2, 5912]],
  [52, 18, ['credit', 'LOJA DE TV', 899, 5732, 10]],
  [50, 9, ['box']],
  [50, 10, ['deposit', 1500]],
  [48, 14, ['debit', 'POSTO IPIRANGA', 180, 5541]],
  [45, 20, ['out', 'maria@outrobanco.example', 80, 'Presente']],
  [44, 11, ['debit', 'CINEMARK', 56, 7832]],
  [42, 9, ['debit', 'CASA E CONSTRUCAO', 135, 5200]],
  [40, 16, ['credit', 'CURSO ONLINE DE INGLES', 49.9, 8299, 1]],
  [38, 12, ['in', 'João Pereira', 230, 'Divisão da conta']],
  [33, 9, ['in', 'Empresa X Ltda', 5000, 'Pagamento de serviços']],
  [32, 11, ['debit', 'SUPERMERCADO BOM PRECO', 412.3, 5411]],
  [31, 13, ['out', 'bruno@example.com', 1200, 'Aluguel']],
  [30, 10, ['boleto', 'CIA PAULISTA DE ENERGIA', 203.55]],
  [29, 19, ['debit', 'IFOOD *RESTAURANTE', 68.5, 5812]],
  [28, 9, ['pay-closed']],
  [27, 8, ['debit', '99 TAXI', 31.9, 4121]],
  [26, 14, ['credit', 'STREAMING PLUS', 54.9, 4899, 1]],
  [25, 17, ['debit', 'LOJA DE CALCADOS', 349.9, 5661]],
  [24, 10, ['refund', 'LOJA DE CALCADOS']],
  [22, 10, ['debit', 'LOJA ONLINE BRASIL', 189.9, 5999]],
  [21, 11, ['dispute', 'LOJA ONLINE BRASIL']],
  [21, 12, ['credit', 'MUSICA PREMIUM', 21.9, 4899, 1]],
  [20, 9, ['debit', 'FARMACIA POPULAR', 48.6, 5912]],
  [14, 11, ['debit', 'PADARIA SAO JOSE', 18.4, 5462]],
  [9, 13, ['debit', 'SUPERMERCADO BOM PRECO', 356.12, 5411]],
  [6, 12, ['credit', 'STREAMING PLUS', 54.9, 4899, 1]],
  [5, 20, ['debit', 'RESTAURANTE SABOR CASEIRO', 78, 5812]],
  [4, 9, ['debit', 'UBER *TRIP', 23.8, 4121]],
  [3, 11, ['debit', 'FARMACIA POPULAR', 39.9, 5912]],
  [2, 9, ['in', 'Empresa X Ltda', 5000, 'Pagamento de serviços']],
  [1, 10, ['boleto', 'CIA PAULISTA DE ENERGIA', 198.4]],
  [1, 18, ['credit', 'MUSICA PREMIUM', 21.9, 4899, 1]],
  [0, 8, ['debit', 'PADARIA SAO JOSE', 23.9, 5462]],
]

const reais = (n: number) => Math.round(n * 100)

export function seedState(now: number): State {
  const s = emptyState(now)
  let t = now
  const c = new Ctx(s, () => t, () => {}, () => {})
  c.suppress = true
  const at = (daysAgo: number, hour: number) => {
    const midnight = dayMs(brtDay(now - daysAgo * 86_400_000))
    t = Math.min(now - 60_000, midnight + hour * 3600_000)
  }

  // ---- the account, from 62 days ago: keys, cards, credit, the box
  at(62, 8)
  s.keys.push(
    { id: c.uid('key'), type: 'EMAIL', value: 'ana@example.com', created_at: c.iso() },
    { id: c.uid('key'), type: 'PHONE', value: '+5511912345678', created_at: c.iso() },
    { id: c.uid('key'), type: 'EVP', value: 'a3c1f7d2-5b8e-4f06-9c41-2d7e8b6a0f13', created_at: c.iso() },
  )
  const virtual = issueCard(c, 'VIRTUAL')
  issueCard(c, 'PHYSICAL')
  // The credit line: closes 4 days ago this month, so an invoice is waiting to be paid.
  const closingDay = Math.min(28, Number(brtDay(now - 4 * 86_400_000).slice(8)))
  s.credit = { id: c.uid('cl'), limitCents: reais(1000), closingDay, rate: 8.9 }
  let closing = addMonths(c.today(), 0, closingDay)
  if (closing <= c.today()) closing = addMonths(c.today(), 1, closingDay)
  s.invoices.push({ id: c.uid('inv'), status: 'OPEN', closing, due: addDays(closing, 10), items: [] })
  let box!: BoxRec

  const closed = () => s.invoices.find((i) => i.status === 'CLOSED')
  const bought: Record<string, string> = {}

  for (const [d, h, e] of timeline) {
    at(d, h)
    refreshCredit(c)
    switch (e[0]) {
      case 'in': {
        const known = Object.entries(directory).find(([, p]) => p.name === e[1])
        receivePix(c, { key: s.keys[0].value, from: known?.[1] ?? { name: e[1], document: '**.345.678/0001-**', bank: 'Banco Horizonte' }, cents: reais(e[2]), description: e[3] })
        break
      }
      case 'out':
        sendPix(c, { key: e[1], to: directory[e[1]], cents: reais(e[2]), description: e[3] })
        break
      case 'debit':
      case 'credit': {
        const card = virtual
        const a = authorize(c, {
          pan: card.pan, month: card.month, year: card.year, cvv: card.cvv, cents: reais(e[2]), merchant: e[1], mcc: String(e[3]), country: 'BR', channel: 'ONLINE',
          fn: e[0] === 'credit' ? 'CREDIT' : 'DEBIT', installments: e[4] ?? 1,
        })
        if (a.status !== 'APPROVED') throw new Error(`seed: ${e[1]} declined: ${a.reason}`)
        clear(c, a.purchase)
        bought[e[1]] = a.purchase.id
        break
      }
      case 'limit':
        s.credit!.limitCents = reais(4000)
        s.limitRequests.push({
          id: c.uid('lim'), account_id: s.account.id, current_limit: { amount: '1000.00', currency: 'BRL' }, requested: { amount: '4000.00', currency: 'BRL' }, status: 'APPROVED',
          granted: { amount: '4000.00', currency: 'BRL' }, reason: '', decided_by: 'analista', created_at: c.iso(), decided_at: c.iso(), score: 560,
        })
        break
      case 'box':
        box = createBox(c, 'Reserva de emergência', reais(10000))
        break
      case 'refund':
        refundPurchase(c, s.purchases.find((p) => p.id === bought[e[1]])!, reais(349.9)) // the shoes went back
        break
      case 'dispute':
        openDispute(c, virtual, s.purchases.find((p) => p.id === bought[e[1]])!, { reason: 'NOT_RECEIVED', description: 'Paguei há 20 dias e o pedido nunca chegou.' })
        break
      case 'boleto': {
        const b = issueBoleto(c, { cents: reais(e[2]), due: c.today(), payee: e[1], behavior: '' })
        c.assertCanSpend(b.cents)
        c.post({ type: 'BOLETO_PAYMENT', direction: 'DEBIT', cents: b.cents, counterparty: e[1], description: 'Pagamento de boleto' })
        c.spent(b.cents, 'BILLS', e[1])
        s.boletoPayments.push({ id: c.uid('bol'), line: b.line, status: 'COMPLETED', failure: '', payee: e[1], bank: b.bank, due: b.due, cents: b.cents, scheduledFor: c.today(), at: c.iso() })
        break
      }
      case 'pay-closed': {
        const inv = closed()
        if (inv) payInvoice(c, inv, figures(inv).remaining)
        break
      }
      case 'deposit':
        depositToBox(c, box, reais(e[1]), '')
        break
    }
  }

  // ---- today: the box has earned two months, a temporary card, a wallet, a boleto to pay, a scheduled one
  t = now - 90_000
  yieldDays(c, box, 60)
  box.roundUp = true
  issueCard(c, 'TEMPORARY')
  s.tokens[virtual.id] = [{ id: c.uid('tok'), cardId: virtual.id, wallet: 'APPLE_PAY', device_name: 'iPhone da Ana', status: 'ACTIVE', last4: '4821', token_pan: '9999980000004821' }]
  issueBoleto(c, { cents: reais(189.9), due: addDays(c.today(), 10), payee: 'CIA PAULISTA DE ENERGIA', behavior: '' })
  const water = issueBoleto(c, { cents: reais(96.35), due: addDays(c.today(), 9), payee: 'SABESP', behavior: '' })
  s.boletoPayments.push({ id: c.uid('bol'), line: water.line, status: 'SCHEDULED', failure: '', payee: water.payee, bank: water.bank, due: water.due, cents: water.cents, scheduledFor: addDays(c.today(), 8), at: c.iso() })

  // contacts the way the real seed leaves them, with two favorites
  for (const x of s.contacts) {
    if (x.name === 'Maria Oliveira') { x.favorite = true; x.nickname = 'Maria' }
    if (x.name === 'Bruno Lima') { x.favorite = true; x.nickname = 'Aluguel' }
  }
  s.budgets.push({ category: 'TOTAL', cents: reais(3500) }, { category: 'FOOD', cents: reais(700) }, { category: 'TRANSPORT', cents: reais(120) }, { category: 'SUBSCRIPTIONS', cents: reais(100) })
  s.sessions.push(
    { id: 'sess_current', device: 'Este navegador (demonstração)', ip: '', created_at: new Date(now).toISOString(), last_used_at: new Date(now).toISOString() },
    { id: 'sess_iphone', device: 'App no iPhone', ip: '189.40.12.7', created_at: new Date(now - 6 * 86_400_000).toISOString(), last_used_at: new Date(now - 3 * 3600_000).toISOString() },
    { id: 'sess_firefox', device: 'Firefox no Windows', ip: '177.8.91.20', created_at: new Date(now - 20 * 86_400_000).toISOString(), last_used_at: new Date(now - 2 * 86_400_000).toISOString() },
  )
  // Only what happened in the last day or two is news.
  for (const n of s.notifications) n.read = now - Date.parse(n.occurred_at) > 30 * 3600_000
  s.idempotency = {}
  s.idempotencyFp = {}
  return s
}

/** Examples to try: a boleto to pay, a Pix QR Code to pay, keys to send to. */
export function demoTips(s: State): { boleto: string; keys: { key: string; name: string }[] } {
  const b = [...s.boletos].reverse().find((x) => x.payee === 'CIA PAULISTA DE ENERGIA' && !s.boletoPayments.some((p) => p.line === x.line))
  return {
    boleto: b ? formatLine(b.line) : '',
    keys: Object.entries(directory).map(([key, p]) => ({ key, name: p.name })),
  }
}

export { OWN_CPF }
