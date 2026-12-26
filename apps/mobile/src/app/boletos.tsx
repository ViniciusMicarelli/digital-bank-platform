import { addBRL, createSubmissionKey, errorMessage, formatBRL, type BoletoPayment, type BoletoQuote } from '@bank/core'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { Barcode, Check, ReceiptText } from 'lucide-react-native'
import { View } from 'react-native'
import { Button, Card, Field, Loading, MoneyField, Muted, Notice, Row, Sandbox, Screen, Txt } from '../components/ui'
import { font } from '../lib/theme'
import { api } from '../lib/client'
import { BoletoValidationError, boletoFingerprint, boletoOutcome, boletoStatus, displayDate, prepareBoleto, todaySP, type BoletoSubmission } from '../lib/boletos'
import { date, useAccount, useAccounts } from '../lib/queries'

export default function Boletos() {
  const account = useAccount()
  const accounts = useAccounts()
  const qc = useQueryClient()
  const [line, setLine] = useState('')
  const [quote, setQuote] = useState<BoletoQuote | null>(null)
  const [when, setWhen] = useState(() => displayDate(todaySP()))
  const [review, setReview] = useState<BoletoSubmission | null>(null)
  const [done, setDone] = useState<BoletoPayment | null>(null)
  const [error, setError] = useState('')
  const [amount, setAmount] = useState<string | null>(null)
  const [canceling, setCanceling] = useState<BoletoPayment | null>(null)
  const [cancelError, setCancelError] = useState('')
  const payKey = useRef(createSubmissionKey()).current
  const base = `/v1/accounts/${account?.id}/boleto-payments`
  const payments = useQuery({
    queryKey: ['boletos', account?.id], enabled: !!account,
    queryFn: async () => (await api<{ payments: BoletoPayment[] }>('GET', base)).payments,
    refetchInterval: 30_000,
  })
  const reset = () => { setQuote(null); setLine(''); setReview(null); setDone(null); setError(''); setWhen(displayDate(todaySP())) }
  const lookup = useMutation({
    mutationFn: (l: string) => api<BoletoQuote>('POST', '/v1/boletos/lookup', { body: { line: l } }),
    onSuccess: (q) => { setQuote(q); setWhen(displayDate(todaySP())); setError(''); setDone(null) },
    onError: (e) => { setQuote(null); setError(errorMessage(e)) },
  })
  const pay = useMutation({
    mutationFn: (submission: BoletoSubmission) => {
      // A review from yesterday must not silently become today's payment.
      if (!quote || submission.accountId !== account?.id || (submission.body.scheduled_for && submission.date <= todaySP())) {
        throw new BoletoValidationError('Revise a data do pagamento antes de confirmar.')
      }
      prepareBoleto(account.id, quote, displayDate(submission.date))
      return api<BoletoPayment>('POST', `/v1/accounts/${submission.accountId}/boleto-payments`, {
        body: submission.body, idempotent: payKey.forSubmission(boletoFingerprint(submission)),
      })
    },
    onSuccess: (p) => {
      payKey.reset(); setDone(p); setReview(null); setQuote(null); setLine(''); setError('')
      for (const key of ['boletos', 'balance', 'statement', 'spending', 'budgets']) qc.invalidateQueries({ queryKey: [key] })
    },
    onError: (e) => setError(e instanceof BoletoValidationError ? e.message : errorMessage(e)),
  })
  const cancel = useMutation({
    mutationFn: (p: BoletoPayment) => api('DELETE', `/v1/accounts/${account!.id}/boleto-payments/${p.id}`),
    onSuccess: () => { setCanceling(null); setCancelError(''); qc.invalidateQueries({ queryKey: ['boletos'] }) },
    onError: (e) => { setCancelError(errorMessage(e)); qc.invalidateQueries({ queryKey: ['boletos'] }) },
  })
  const issue = useMutation({
    mutationFn: () => api<{ formatted_line: string }>('POST', '/v1/sandbox/boletos', { body: { amount, due_date: todaySP(), payee_name: 'CIA DE SANEAMENTO' } }),
    onSuccess: (r) => { reset(); setLine(r.formatted_line); lookup.mutate(r.formatted_line) },
    onError: (e) => setError(errorMessage(e)),
  })
  const beginReview = () => {
    try { setReview(prepareBoleto(account?.id, quote!, when)); setError('') }
    catch (e) { setError(e instanceof BoletoValidationError ? e.message : errorMessage(e)) }
  }
  const outcome = done && boletoOutcome(done)
  const busy = pay.isPending || lookup.isPending || issue.isPending
  if (accounts.isLoading) return <Screen><Loading /></Screen>
  if (!account) return <Screen>{accounts.isError ? <><Notice>{errorMessage(accounts.error)}</Notice><Button title="Tentar de novo" loading={accounts.isFetching} onPress={() => { accounts.refetch() }} /></> : <Muted>Nenhuma conta disponível para pagar boletos.</Muted>}</Screen>
  return (
    <Screen>
      <Card title={review ? 'Revise o boleto' : 'Pagar boleto'} icon={Barcode}>
        {done && outcome ? (
          <>
            <Notice tone={outcome.tone}>{outcome.text}</Notice>
            <Txt variant="title">{formatBRL(done.amount)}</Txt>
            <Muted>{done.payee.name}</Muted>
            <Button title="Pagar outro boleto" variant="secondary" onPress={reset} />
          </>
        ) : !quote ? (
          <>
            <Field label="Linha digitável" keyboardType="number-pad" multiline value={line} editable={!busy} onChangeText={setLine} />
            <Button title="Consultar" disabled={!line.trim() || issue.isPending} loading={lookup.isPending} onPress={() => { setError(''); lookup.mutate(line) }} />
          </>
        ) : (
          <>
            <Row icon={Barcode} tone="amber" title={quote.payee.name} subtitle={`${quote.payee.bank} · vence ${date(quote.due_date)}`} />
            <Muted>{quote.payee.document}</Muted>
            <Txt variant="caption" selectable>{quote.formatted_line}</Txt>
            <Muted>Valor {formatBRL(quote.nominal)} · multa e juros {formatBRL(addBRL(quote.fine.amount, quote.interest.amount))}</Muted>
            <Txt variant="title">{formatBRL(quote.total)}</Txt>
            {review ? (
              <>
                <Txt>Data do pagamento: {displayDate(review.date)}</Txt>
                <Muted>{review.body.scheduled_for ? 'O boleto será pago nessa data com o saldo disponível. O agendamento não reserva saldo e pode ser cancelado antes da execução.' : 'O valor será debitado agora da sua conta.'}</Muted>
                <Button title={review.body.scheduled_for ? 'Confirmar agendamento' : 'Confirmar pagamento'} loading={pay.isPending} onPress={() => { setError(''); pay.mutate(review) }} />
                <Button title="Voltar e editar" variant="ghost" disabled={pay.isPending} onPress={() => { setReview(null); setError('') }} />
              </>
            ) : (
              <>
                <Field label="Data do pagamento" placeholder="DD/MM/AAAA" keyboardType="numbers-and-punctuation" value={when} onChangeText={setWhen}
                  hint="Hoje para pagar agora, ou uma data futura até o vencimento. Use DD/MM/AAAA." />
                <Button title="Revisar pagamento" onPress={beginReview} />
                <Button title="Trocar boleto" variant="ghost" onPress={reset} />
              </>
            )}
          </>
        )}
        <Notice>{error}</Notice>
      </Card>
      <Card title="Pagamentos" icon={ReceiptText} index={1}>
        {payments.isLoading ? <Loading /> : payments.isError && !payments.data ? (
          <><Notice>{errorMessage(payments.error)}</Notice><Button title="Tentar carregar pagamentos" loading={payments.isFetching} onPress={() => { payments.refetch() }} /></>
        ) : !payments.data?.length ? <Muted>Nenhum boleto pago ou agendado ainda.</Muted> : payments.data.map((p) => (
          <View key={p.id} style={{ gap: 8 }}>
            <Row icon={p.status === 'COMPLETED' ? Check : Barcode} tone={p.status === 'COMPLETED' ? 'green' : p.status === 'SCHEDULED' ? 'brand' : 'amber'} title={p.payee.name || 'Boleto'}
              subtitle={`${boletoStatus[p.status] ?? p.status} · ${p.status === 'SCHEDULED' ? `para ${date(p.scheduled_for)}` : date(p.created_at)}${p.failure_reason ? ` · ${p.failure_reason}` : ''}`}
              right={<Txt variant="label" style={{ fontFamily: font.semibold }}>{formatBRL(p.amount)}</Txt>} />
            {p.status === 'SCHEDULED' && <Button title={`Cancelar agendamento de ${p.payee.name || 'boleto'}`} variant="ghost" disabled={cancel.isPending} onPress={() => { setCanceling(p); setCancelError('') }} />}
          </View>
        ))}
        {payments.isError && payments.data && <Notice tone="amber">Não foi possível atualizar os pagamentos. Os dados podem estar desatualizados.</Notice>}
        {payments.data && <Button title="Atualizar pagamentos" variant="ghost" loading={payments.isFetching} onPress={() => { payments.refetch() }} />}
      </Card>
      {canceling && (
        <Card title="Cancelar este agendamento?">
          <Muted>{canceling.payee.name} · {formatBRL(canceling.amount)} · {date(canceling.scheduled_for)}</Muted>
          <Muted>O boleto deixará de ser pago automaticamente. Se já estiver em execução, o banco recusará o cancelamento.</Muted>
          <Notice>{cancelError}</Notice>
          <Button title="Confirmar cancelamento" variant="danger" loading={cancel.isPending} onPress={() => { setCancelError(''); cancel.mutate(canceling) }} />
          <Button title="Manter agendamento" variant="ghost" disabled={cancel.isPending} onPress={() => setCanceling(null)} />
        </Card>
      )}
      {!quote && !done && <Sandbox>
        <MoneyField label="Gerar boleto de" onValue={setAmount} />
        <Button title="Gerar e consultar" disabled={!amount || busy} loading={issue.isPending} onPress={() => { setError(''); issue.mutate() }} />
      </Sandbox>}
    </Screen>
  )
}
