import { formatBRL, type Money } from './money'

export interface Account {
  id: string
  holder_name: string
  branch: string
  number: string
  status: 'ACTIVE' | 'BLOCKED' | 'CLOSED'
  opened_at: string
}

export interface Balance {
  available: Money
  posted: Money
  pending: Money
}

export interface FeedItem {
  id: string
  type: string
  direction: 'DEBIT' | 'CREDIT'
  amount: Money
  counterparty_name: string
  description: string
  occurred_at: string
  end_to_end_id?: string
}

export interface Receipt {
  item: FeedItem
  holder_name: string
  branch: string
  number: string
  counterparty_branch: string
  counterparty_number: string
  authentication_code: string
}

export interface Profile {
  full_name: string
  cpf: string
  birth_date: string
  phone: string
  kyc_status: 'NOT_STARTED' | 'PENDING' | 'APPROVED' | 'REJECTED' | 'MANUAL_REVIEW'
  kyc_reason: string
  address: { postal_code: string; street: string; number: string; complement: string; district: string; city: string; state: string }
}

export interface PixKey {
  id: string
  type: 'CPF' | 'EMAIL' | 'PHONE' | 'EVP'
  value: string
  created_at: string
}

export interface Party {
  name: string
  document: string
  bank: string
}

export interface PixTransfer {
  id: string
  status: string
  key: string
  counterparty: Party
  amount: Money
  description: string
  created_at: string
  refunded?: Money
}

/** A Pix contestation (simulated MED). The receiver's view has no reason, description or payer. */
/** The states the backend really sends: REQUESTED (not blocked yet), BLOCKED (analysis), ACCEPTING / REJECTING / EXPIRING (decided, money moving), then a final one. */
export type ContestationStatus = 'REQUESTED' | 'BLOCKED' | 'ACCEPTING' | 'REJECTING' | 'EXPIRING' | 'RETURNED' | 'REJECTED' | 'EXPIRED' | 'NOT_RECOVERABLE'

/** Longest free text (description of a contestation, reason of a decision) the backend accepts. */
export const contestationTextMax = 280
export interface PixContestation {
  id: string
  end_to_end_id: string
  status: ContestationStatus
  role: 'PAYER' | 'RECEIVER'
  blocked: Money
  returned: Money
  created_at: string
  updated_at: string
  analysis_deadline_at?: string
  // payer only
  transfer_id?: string
  amount?: Money
  unrecoverable?: Money
  reason?: 'SCAM' | 'ACCOUNT_TAKEOVER'
  description?: string
  decision?: 'ACCEPT' | 'REJECT'
  decision_reason?: string
  // receiver only
  released?: boolean
  // analysts
  payer_account_id?: string
  receiver_account_id?: string
  decided_by?: string
  approved_by?: string
  needs_second_analyst?: boolean
}

export const contestationReasons: Record<string, string> = {
  SCAM: 'Caí em um golpe',
  ACCOUNT_TAKEOVER: 'Minha conta foi invadida',
}

export const contestationStatusLabels: Record<ContestationStatus, string> = {
  REQUESTED: 'Em abertura',
  BLOCKED: 'Em análise',
  ACCEPTING: 'Devolvendo o valor',
  REJECTING: 'Liberando o valor',
  EXPIRING: 'Liberando o valor',
  RETURNED: 'Devolvido',
  REJECTED: 'Recusada',
  EXPIRED: 'Prazo encerrado',
  NOT_RECOVERABLE: 'Sem saldo para bloquear',
}

export type ContestationTone = 'amber' | 'green' | 'slate' | 'red'
export const contestationTone: Record<ContestationStatus, ContestationTone> = {
  REQUESTED: 'amber', BLOCKED: 'amber', ACCEPTING: 'amber', REJECTING: 'amber', EXPIRING: 'amber',
  RETURNED: 'green', REJECTED: 'slate', EXPIRED: 'slate', NOT_RECOVERABLE: 'red',
}

/** A contestation whose money is settled: nothing else will happen to it. */
export const contestationIsFinal = (s: ContestationStatus) => s === 'RETURNED' || s === 'REJECTED' || s === 'EXPIRED' || s === 'NOT_RECOVERABLE'

/** What the screen says about the money: the blocked amount only exists once the block ran. */
export function contestationStep(c: Pick<PixContestation, 'status' | 'blocked' | 'returned'>, money: (m: Money) => string): { block: [string, boolean]; decision: [string, boolean] } {
  const s = c.status
  const block: [string, boolean] = s === 'REQUESTED' ? ['Bloqueando o valor na conta de quem recebeu', false]
    : s === 'NOT_RECOVERABLE' ? ['Nada para bloquear na conta de quem recebeu', true]
    : [`Valor bloqueado: ${money(c.blocked)}`, true]
  const decision: [string, boolean] = s === 'RETURNED' ? [`Devolvido a você: ${money(c.returned)}`, true]
    : s === 'REJECTED' ? ['Contestação recusada, o valor foi liberado', true]
    : s === 'EXPIRED' ? ['Prazo da análise encerrado, o valor foi liberado', true]
    : s === 'ACCEPTING' ? ['Decisão tomada: devolvendo o valor a você', false]
    : s === 'REJECTING' || s === 'EXPIRING' ? ['Decisão tomada: liberando o valor', false]
    : ['Decisão do banco', s === 'NOT_RECOVERABLE']
  return { block, decision }
}

export interface CardSecurityControls {
  frozen: boolean
  allow_online: boolean
  allow_international: boolean
  allow_contactless: boolean
  monthly_spend_limit_cents: number | null
}

export type CardControlsPatch = Partial<CardSecurityControls>

export interface Card {
  id: string
  kind: 'PHYSICAL' | 'VIRTUAL' | 'TEMPORARY'
  status: 'ACTIVE' | 'BLOCKED' | 'CANCELLED'
  status_reason: string
  /** Temporary cards: when they stop working. */
  valid_until?: string
  last4: string
  holder_name: string
  expiry_month: number
  expiry_year: number
  controls: { online: boolean; international: boolean; contactless: boolean }
  frozen?: boolean
  monthly_spend_limit_cents?: number | null
  security_controls?: CardSecurityControls
  /** The spending limit per calendar month and what was used of it, when set. */
  monthly_limit?: { amount: Money; used: Money }
}

export interface CardDetails {
  pan: string
  expiry_month: number
  expiry_year: number
  cvv: string
}

export interface CardToken {
  id: string
  wallet: string
  device_name: string
  status: 'ACTIVE' | 'SUSPENDED' | 'DELETED'
  last4: string
  token_pan?: string
}

export interface CreditLine {
  id: string
  status: string
  limit: Money
  used: Money
  available: Money
  closing_day: number
  monthly_interest_rate: number
  /** Installments of past purchases still to come (part of used). */
  upcoming_installments?: Money
}

export interface InstallmentPlan {
  description: string
  total: Money
  installments: number
  billed: number
  installment_amount: Money
  remaining: Money
  purchased_at: string
}

export interface Invoice {
  id: string
  status: 'OPEN' | 'CLOSED' | 'PAID' | 'OVERDUE'
  closing_date: string
  due_date: string
  total: Money
  paid: Money
  remaining: Money
  minimum_payment?: Money
  items?: { kind: string; amount: Money; description: string; occurred_at: string }[]
}

export interface PlanQuote {
  installments: number
  installment: Money
  total: Money
  interest: Money
  monthly_rate: number
  /** CET: total yearly cost, in percent. */
  annual_cost: number
}

export interface BoletoQuote {
  line: string
  formatted_line: string
  payee: { name: string; document: string; bank: string }
  due_date: string
  nominal: Money
  fine: Money
  interest: Money
  total: Money
}

export interface BoletoPayment {
  id: string
  status: string
  failure_reason: string
  payee: { name: string; bank: string }
  due_date: string
  amount: Money
  scheduled_for: string
  created_at: string
}

export interface Notification {
  id: string
  category: string
  title: string
  body: string
  occurred_at: string
  read: boolean
}

export type DisputeReason = 'NOT_RECOGNIZED' | 'NOT_RECEIVED' | 'DUPLICATE' | 'WRONG_AMOUNT' | 'CANCELLED'

export interface Dispute {
  id: string
  authorization_id: string
  card_id: string
  account_id: string
  reason: DisputeReason
  amount: Money
  description: string
  status: 'OPEN' | 'WON' | 'LOST'
  decided_by: string
  decision_reason: string
  created_at: string
  decided_at?: string
  merchant_name: string
  purchased_at: string
  /** After an accepted dispute: the merchant may re-present it and the network arbitrates (absent before that). */
  case_stage?: DisputeCaseStage
  final_outcome?: 'WON' | 'LOST'
  representment_by?: string
  representment_reason?: string
  representment_at?: string
  arbitrated_at?: string
  final_decision_reason?: string
  final_decided_at?: string
  version?: number
}

export type DisputeCaseStage = 'CHARGEBACK_DECIDED' | 'REPRESENTMENT' | 'ARBITRATION' | 'FINAL'

/** How a dispute reads to the customer: a badge tone, a short status and one sentence about the money. */
export function disputeProgress(d: Pick<Dispute, 'status' | 'case_stage' | 'final_outcome'>): { tone: 'amber' | 'green' | 'red'; label: string; note: string } {
  if (d.status === 'OPEN') return { tone: 'amber', label: 'em análise', note: 'Avisamos quando ela for analisada.' }
  if (d.status === 'LOST') return { tone: 'red', label: 'recusada', note: '' }
  switch (d.case_stage) {
    case 'REPRESENTMENT':
      return { tone: 'amber', label: 'reapresentada pelo estabelecimento', note: 'O estabelecimento contestou o estorno. O valor estornado continua com você enquanto a bandeira analisa.' }
    case 'ARBITRATION':
      return { tone: 'amber', label: 'em arbitragem', note: 'A bandeira decide o caso. O valor estornado continua com você.' }
    case 'FINAL':
      return d.final_outcome === 'LOST'
        ? { tone: 'green', label: 'estorno mantido', note: 'A arbitragem não foi favorável, mas o banco assumiu o prejuízo: o valor estornado é seu.' }
        : { tone: 'green', label: 'estorno definitivo', note: 'A decisão final foi a seu favor.' }
    default:
      return { tone: 'green', label: 'estornada', note: '' }
  }
}

export interface CardPurchase {
  id: string
  status: 'APPROVED' | 'DECLINED' | 'CLEARED' | 'REVERSED'
  response_code: string
  reason: string
  amount: Money
  cleared_amount: Money
  refunded_amount: Money
  merchant_name: string
  function: 'DEBIT' | 'CREDIT'
  installments?: number
  created_at: string
  dispute?: Dispute
}

export const disputeReasons: Record<DisputeReason, string> = {
  NOT_RECOGNIZED: 'Não reconheço esta compra',
  NOT_RECEIVED: 'Não recebi o produto ou serviço',
  DUPLICATE: 'Fui cobrado duas vezes',
  WRONG_AMOUNT: 'Valor diferente do combinado',
  CANCELLED: 'Cancelei e continuei sendo cobrado',
}

export interface SavingsBox {
  id: string
  name: string
  goal?: Money
  balance: Money
  yielded: Money
  status: 'ACTIVE' | 'CLOSED'
  created_at: string
  annual_rate_bp: number
  /** The monthly deposit, when there is one. */
  schedule?: SavingsSchedule
  /** Debit card purchases are rounded up into this box. */
  round_up?: boolean
  movements?: SavingsMovement[]
}

/** A monthly deposit from the checking account into a box. */
export interface SavingsSchedule {
  amount: Money
  /** 1..28 of every month. */
  day: number
  /** YYYY-MM-DD. */
  next_run: string
  /** Why the last run moved nothing (e.g. INSUFFICIENT_FUNDS); empty if it ran. */
  last_failure: string
}

export interface SavingsMovement {
  id: string
  kind: 'DEPOSIT' | 'WITHDRAWAL' | 'YIELD'
  /** Deposits made by the bank for the customer. */
  source?: '' | 'ROUND_UP' | 'SCHEDULE'
  amount: Money
  status: 'PENDING' | 'COMPLETED' | 'FAILED'
  failure_reason: string
  created_at: string
}

export interface SavingsSummary {
  boxes: SavingsBox[]
  total: Money
  yielded: Money
}

export type SpendingCategory =
  | 'FOOD' | 'TRANSPORT' | 'SHOPPING' | 'SUBSCRIPTIONS' | 'HEALTH' | 'LEISURE' | 'TRAVEL' | 'HOME' | 'EDUCATION' | 'BILLS' | 'TRANSFERS' | 'OTHER'

export interface SpendingSummary {
  month: string
  total: Money
  previous_total: Money
  categories: { category: SpendingCategory; amount: Money; count: number }[]
  merchants: { name: string; category: SpendingCategory; amount: Money; count: number }[]
}

/** Label and chart color of each spending category (the same in both themes). */
export const spendingCategories: Record<SpendingCategory, { label: string; color: string }> = {
  FOOD: { label: 'Alimentação', color: '#f59e0b' },
  TRANSPORT: { label: 'Transporte', color: '#0ea5e9' },
  SHOPPING: { label: 'Compras', color: '#8b5cf6' },
  SUBSCRIPTIONS: { label: 'Assinaturas', color: '#ec4899' },
  HEALTH: { label: 'Saúde', color: '#10b981' },
  LEISURE: { label: 'Lazer', color: '#f97316' },
  TRAVEL: { label: 'Viagens', color: '#06b6d4' },
  HOME: { label: 'Casa', color: '#84cc16' },
  EDUCATION: { label: 'Educação', color: '#6366f1' },
  BILLS: { label: 'Contas e boletos', color: '#64748b' },
  TRANSFERS: { label: 'Pix e transferências', color: '#14b8a6' },
  OTHER: { label: 'Outros', color: '#a1a1aa' },
}

export type BudgetCategory = SpendingCategory | 'TOTAL'

/** A monthly budget with what was spent against it in the month asked for. */
export interface Budget {
  category: BudgetCategory
  amount: Money
  spent: Money
}

/** Name of what a budget is on. */
export const budgetLabel = (c: BudgetCategory) => (c === 'TOTAL' ? 'Total do mês' : spendingCategories[c].label)

/** Where a budget stands: under 80%, from 80%, or at / over 100% (the alerts' thresholds). */
export function budgetState(b: Budget): { pct: number; state: 'ok' | 'near' | 'over'; label: string } {
  const amount = Number(b.amount.amount)
  const pct = amount > 0 ? (Number(b.spent.amount) / amount) * 100 : 0
  if (pct >= 100) return { pct, state: 'over', label: pct > 100 ? 'Estourado' : 'No limite' }
  if (pct >= 80) return { pct, state: 'near', label: 'Perto do limite' }
  return { pct, state: 'ok', label: 'Dentro do orçamento' }
}

/** The month before or after a YYYY-MM month. */
export function shiftMonth(month: string, delta: number): string {
  const [y, m] = month.split('-').map(Number)
  const d = new Date(Date.UTC(y, m - 1 + delta, 1))
  return `${d.getUTCFullYear()}-${String(d.getUTCMonth() + 1).padStart(2, '0')}`
}

/** "Novembro de 2026" for 2026-11. */
export function monthLabel(month: string): string {
  const [y, m] = month.split('-').map(Number)
  const s = new Date(Date.UTC(y, m - 1, 15)).toLocaleDateString('pt-BR', { month: 'long', year: 'numeric', timeZone: 'UTC' })
  return s.charAt(0).toUpperCase() + s.slice(1)
}

export interface LimitRequest {
  id: string
  account_id: string
  current_limit: Money
  requested: Money
  status: 'APPROVED' | 'REJECTED' | 'IN_REVIEW'
  granted: Money
  reason: string
  decided_by: string
  created_at: string
  decided_at?: string
  /** The customer's score when the request was analyzed. */
  score?: number
  // Back office only.
  holder_name?: string
  customer_id?: string
  used?: Money
}

export interface PixContact {
  key: string
  name: string
  bank_name: string
  nickname: string
  favorite: boolean
  last_sent_at?: string
  times_sent: number
}

export type ScoreBand = 'LOW' | 'FAIR' | 'GOOD' | 'EXCELLENT'
export type ScoreFactorCode = 'PAYMENT_HISTORY' | 'LATE_PAYMENTS' | 'OVERDUE_NOW' | 'UTILIZATION' | 'RELATIONSHIP' | 'INVOICE_PLANS'

export interface ScoreFactor {
  code: ScoreFactorCode
  /** Points added (negative: taken) to the base of 500. */
  points: number
  /** A count, the % of the limit used, or months. */
  value: number
}

/** The bank's behaviour score for the card, 0..1000. */
export interface CreditScore {
  score: number
  band: ScoreBand
  factors: ScoreFactor[]
  /** How much more the automatic analysis grants at once (basis points; 0: an analyst decides). */
  auto_increase_bp: number
}

/** Band names; each app colors them with its theme's status tokens (danger, warning, positive, credit). */
export const scoreBands: Record<ScoreBand, string> = { LOW: 'Baixo', FAIR: 'Regular', GOOD: 'Bom', EXCELLENT: 'Excelente' }

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

/** What a factor means to the customer, in pt-BR: a title and the detail behind it. */
export function scoreFactorText(f: ScoreFactor): { title: string; detail: string } {
  switch (f.code) {
    case 'PAYMENT_HISTORY':
      return { title: 'Faturas pagas em dia', detail: f.value ? `${plural(f.value, 'fatura paga', 'faturas pagas')} em dia nos últimos 12 meses.` : 'Pague as faturas até o vencimento para subir o score.' }
    case 'LATE_PAYMENTS':
      return { title: 'Atrasos', detail: f.value ? `${plural(f.value, 'fatura paga', 'faturas pagas')} com atraso nos últimos 12 meses.` : 'Nenhum atraso nos últimos 12 meses.' }
    case 'OVERDUE_NOW':
      return { title: 'Fatura em atraso', detail: f.value ? 'Há uma fatura vencida e não paga agora.' : 'Nenhuma fatura vencida agora.' }
    case 'UTILIZATION':
      return { title: 'Uso do limite', detail: `Você está usando ${f.value}% do limite. Até 30% é o ideal.` }
    case 'RELATIONSHIP':
      return { title: 'Tempo de cartão', detail: f.value ? `${plural(f.value, 'mês', 'meses')} de relacionamento.` : 'Começa a contar no primeiro mês.' }
    case 'INVOICE_PLANS':
      return { title: 'Parcelamento de fatura', detail: f.value ? `${plural(f.value, 'fatura parcelada', 'faturas parceladas')} nos últimos 12 meses.` : 'Nenhuma fatura parcelada nos últimos 12 meses.' }
  }
}

/** One login: where the customer is signed in. */
export interface Session {
  id: string
  /** e.g. "Chrome no macOS", "App no iPhone". */
  device: string
  ip: string
  created_at: string
  last_used_at: string
  /** The session making the request. */
  current: boolean
}

/** "há pouco", "há 3 horas", "há 2 dias": when a session was last used. */
export function lastSeen(iso: string, now = Date.now()): string {
  const min = Math.max(0, Math.round((now - new Date(iso).getTime()) / 60_000))
  if (min < 16) return 'há pouco' // access tokens last 15 minutes: refreshed within that is "now"
  if (min < 60) return `há ${min} minutos`
  const h = Math.round(min / 60)
  if (h < 24) return h === 1 ? 'há 1 hora' : `há ${h} horas`
  const d = Math.round(h / 24)
  return d === 1 ? 'há 1 dia' : `há ${d} dias`
}

export type ClosureBlockerCode =
  | 'BALANCE'
  | 'SAVINGS'
  | 'CREDIT_DEBT'
  | 'UNPAID_INVOICE'
  | 'ACCOUNT_BLOCKED'
  | 'ACCOUNT_CLOSED'
  | 'PAYMENTS_IN_PROGRESS'

/** What stands between an account and its closing. */
export interface ClosureCheck {
  account_id: string
  status: 'ACTIVE' | 'BLOCKED' | 'CLOSED'
  can_close: boolean
  blockers: { code: ClosureBlockerCode; amount?: Money; count?: number; ids?: string[]; reason?: string }[]
  /** Cancelled when the account is closed. */
  will_cancel: { pix_schedules: number; boleto_schedules: number; pix_automatico: number; empty_savings_boxes: number }
}

/** What to do about a blocker, in pt-BR, and where (an app route). */
export function closureBlockerText(b: ClosureCheck['blockers'][number]): { title: string; action: string; route: string } {
  switch (b.code) {
    case 'BALANCE':
      return { title: `Ainda há ${b.amount ? formatBRL(b.amount) : 'saldo'} na conta`, action: 'Transfira tudo por Pix para outra conta sua.', route: '/pix?aba=enviar' }
    case 'SAVINGS':
      return { title: `${b.count === 1 ? '1 caixinha tem' : `${b.count} caixinhas têm`} ${b.amount ? formatBRL(b.amount) : 'dinheiro'}`, action: 'Resgate ou encerre as caixinhas.', route: '/caixinhas' }
    case 'CREDIT_DEBT':
      return { title: `Há ${b.amount ? formatBRL(b.amount) : 'valores'} a pagar no cartão de crédito`, action: 'Pague a fatura e as parcelas que faltam.', route: '/credito' }
    case 'UNPAID_INVOICE':
      return { title: `Há ${b.amount ? formatBRL(b.amount) : 'fatura'} em aberto no cartão de crédito`, action: 'Pague a fatura fechada antes de encerrar.', route: '/credito' }
    case 'ACCOUNT_BLOCKED':
      return {
        title: 'A conta está bloqueada',
        action: b.reason ? `Motivo: ${b.reason}. Entre em contato com o suporte para desbloquear.` : 'Entre em contato com o suporte para desbloquear a conta.',
        route: '',
      }
    case 'ACCOUNT_CLOSED':
      return { title: 'Esta conta já está encerrada', action: 'Não é possível encerrar uma conta já encerrada.', route: '' }
    case 'PAYMENTS_IN_PROGRESS':
      return { title: 'Há pagamentos em andamento', action: 'Espere eles terminarem (alguns minutos).', route: '/boletos' }
  }
}

/** Why a card purchase was declined, in pt-BR (as is when unknown). */
const declineReasons: Record<string, string> = {
  'CVV required for card-not-present purchases': 'o código de segurança (CVV) não foi informado',
  'amount above the single purchase limit': 'o valor passa do máximo por compra',
  'card blocked': 'o cartão está bloqueado',
  'card cancelled': 'o cartão foi cancelado',
  'card expired': 'o cartão está vencido',
  'contactless disabled': 'o pagamento por aproximação está desligado',
  'expiry date does not match': 'a validade informada não confere',
  'international purchases disabled': 'as compras internacionais estão desligadas',
  'merchant category not allowed': 'este tipo de estabelecimento não é permitido',
  'online purchases disabled': 'as compras online estão desligadas',
  'temporary card expired': 'o cartão temporário expirou',
  'wrong CVV': 'o código de segurança (CVV) está errado',
  'card monthly limit': 'passou do limite mensal do cartão',
  'temporary card already used': 'o cartão temporário já foi usado',
  'INSUFFICIENT_FUNDS': 'saldo insuficiente',
  'LIMIT_EXCEEDED': 'passou do limite de transações da conta',
  'ACCOUNT_NOT_ACTIVE': 'a conta não está ativa',
  'CREDIT_LINE_BLOCKED': 'o crédito está bloqueado',
  'INSUFFICIENT_LIMIT': 'limite de crédito insuficiente',
  'NO_CREDIT_LINE': 'o crédito não está ativado',
  'unknown card': 'cartão não reconhecido',
}

export const declineReasonText = (reason: string) => declineReasons[reason] ?? reason

/** How a savings movement reads in the history. */
export function savingsMovementLabel(m: { kind: 'DEPOSIT' | 'WITHDRAWAL' | 'YIELD'; source?: string }): string {
  if (m.source === 'ROUND_UP') return 'Arredondamento'
  if (m.source === 'SCHEDULE') return 'Depósito programado'
  return { DEPOSIT: 'Guardado', WITHDRAWAL: 'Resgate', YIELD: 'Rendimento' }[m.kind]
}
