import { contestationReasons, contestationStatusLabels, createSubmissionKey, errorMessage, formatBRL, type PixContestation, type PixTransfer } from '@bank/core'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, ShieldAlert } from 'lucide-react-native'
import { useRef, useState } from 'react'
import { View } from 'react-native'
import { api } from '../lib/client'
import { dateTime } from '../lib/queries'
import { useTheme } from '../lib/theme'
import { Button, Card, Field, Muted, Notice, Press, Row, Txt } from './ui'

export function useContestations(accountId: string, role: 'payer' | 'receiver') {
  return useQuery({
    queryKey: ['pix', accountId, 'contestations', role],
    queryFn: async () => (await api<{ contestations: PixContestation[] }>('GET', `/v1/accounts/${accountId}/pix/contestations${role === 'receiver' ? '?role=receiver' : ''}`)).contestations,
    refetchInterval: 20_000,
  })
}

/** Contest a sent Pix: the money still on the receiver's account is blocked during the analysis. */
export function ContestForm({ accountId, transfer, onDone, onCancel }: { accountId: string; transfer: PixTransfer; onDone: () => void; onCancel: () => void }) {
  const { c } = useTheme()
  const qc = useQueryClient()
  const [reason, setReason] = useState('SCAM')
  const [description, setDescription] = useState('')
  const [error, setError] = useState('')
  const submissionKey = useRef(createSubmissionKey()).current
  const open = useMutation({
    mutationFn: (idempotent: string) => api('POST', `/v1/accounts/${accountId}/pix/transfers/${transfer.id}/contestations`, { body: { reason, description }, idempotent }),
    onSuccess: () => { submissionKey.reset(); qc.invalidateQueries({ queryKey: ['pix'] }); onDone() },
    onError: (e) => setError(errorMessage(e)),
  })
  return (
    <Card title="Contestar Pix" icon={ShieldAlert}>
      <Txt variant="label" tone="fg2">Pix de {formatBRL(transfer.amount)} para {transfer.counterparty.name}. Se ainda houver saldo na conta de quem recebeu, esse valor fica bloqueado até a análise.</Txt>
      <Txt variant="label" tone="muted">O que aconteceu?</Txt>
      {Object.entries(contestationReasons).map(([k, v]) => (
        <Press key={k} onPress={() => setReason(k)} accessibilityLabel={reason === k ? `${v}, selecionado` : v}>
          <View style={{ flexDirection: 'row', alignItems: 'center', gap: 10, paddingVertical: 6 }}>
            <View style={{ width: 22, height: 22, borderRadius: 11, borderWidth: 2, borderColor: reason === k ? c.brand : c.line,
              backgroundColor: reason === k ? c.brand : 'transparent', alignItems: 'center', justifyContent: 'center' }}>
              {reason === k && <Check size={13} color="#fff" strokeWidth={3} />}
            </View>
            <Txt variant="label">{v}</Txt>
          </View>
        </Press>
      ))}
      <Field label="Conte mais (opcional)" value={description} maxLength={500} onChangeText={setDescription} />
      <Notice tone="amber">Simulação: os prazos e limites deste fluxo são do banco de testes, não as regras oficiais do Banco Central.</Notice>
      <Notice>{error}</Notice>
      <Button title="Enviar contestação" icon={ShieldAlert} loading={open.isPending} onPress={() => open.mutate(submissionKey.forSubmission(JSON.stringify([transfer.id, reason, description])))} />
      <Button title="Voltar" variant="ghost" onPress={onCancel} />
    </Card>
  )
}

function Tracking({ item }: { item: PixContestation }) {
  const decided = ['RETURNED', 'REJECTED', 'EXPIRED', 'NOT_RECOVERABLE'].includes(item.status)
  const steps: [string, boolean][] = [
    ['Contestação aberta', true],
    [item.status === 'NOT_RECOVERABLE' ? 'Nada para bloquear na conta de quem recebeu' : `Valor bloqueado: ${formatBRL(item.blocked)}`, item.status !== 'OPEN'],
    [item.status === 'RETURNED' ? `Devolvido a você: ${formatBRL(item.returned)}` : item.status === 'REJECTED' ? 'Contestação recusada, o valor foi liberado'
      : item.status === 'EXPIRED' ? 'Prazo da análise encerrado, o valor foi liberado' : 'Decisão do banco', decided],
  ]
  return (
    <View accessibilityLabel="Andamento" style={{ gap: 4, paddingBottom: 8 }}>
      {steps.map(([label, done]) => <Txt key={label} variant="caption" tone={done ? 'fg' : 'muted'}>{done ? '✓' : '○'} {label}{done ? '' : ' (aguardando)'}</Txt>)}
    </View>
  )
}

/** The payer's contestations, the receiver's notices, and the sent Pix that can still be contested. */
export function Contestations({ accountId, onContest }: { accountId: string; onContest: (t: PixTransfer) => void }) {
  const mine = useContestations(accountId, 'payer')
  const notices = useContestations(accountId, 'receiver')
  const sent = useQuery({
    queryKey: ['pix', accountId, 'transfers', 'outgoing'],
    queryFn: async () => (await api<{ transfers: PixTransfer[] }>('GET', `/v1/accounts/${accountId}/pix/transfers?direction=outgoing&limit=10`)).transfers,
  })
  const contested = new Set((mine.data ?? []).map((x) => x.transfer_id))
  const contestable = (sent.data ?? []).filter((t) => t.status === 'COMPLETED' && !contested.has(t.id))
  return (
    <>
      <Card title="Pix que você contestou" icon={ShieldAlert}>
        {!mine.data?.length ? <Muted>Você não contestou nenhum Pix.</Muted> : mine.data.map((x) => (
          <View key={x.id}>
            <Row title={`${formatBRL(x.amount)} · ${contestationStatusLabels[x.status]}`}
              subtitle={`${x.reason ? contestationReasons[x.reason] : ''} · ${dateTime(x.created_at)}${x.status === 'BLOCKED' && x.analysis_deadline_at ? ` · decisão até ${dateTime(x.analysis_deadline_at)}` : ''}`} />
            {!!x.decision_reason && <Txt variant="caption" tone="fg2">Motivo da decisão: {x.decision_reason}</Txt>}
            <Tracking item={x} />
          </View>
        ))}
      </Card>
      {!!contestable.length && (
        <Card title="Contestar um Pix enviado" icon={ShieldAlert} index={1}>
          {contestable.map((t) => (
            <Row key={t.id} title={`${t.counterparty.name} · ${formatBRL(t.amount)}`} subtitle={dateTime(t.created_at)}
              onPress={() => onContest(t)} right={<Txt variant="caption" tone="brandStrong">Contestar</Txt>} />
          ))}
        </Card>
      )}
      {!!notices.data?.length && (
        <Card title="Valores bloqueados na sua conta" icon={ShieldAlert} index={2}>
          {notices.data.map((x) => (
            <View key={x.id}>
              <Row title={`${formatBRL(x.blocked)} ${x.released ? 'liberado' : x.status === 'RETURNED' ? 'devolvido ao pagador' : 'bloqueado'}`}
                subtitle={`${contestationStatusLabels[x.status]} · ${dateTime(x.created_at)}`} />
              <Muted>Contestação de um Pix recebido.{x.status === 'BLOCKED' && x.analysis_deadline_at ? ` O banco decide até ${dateTime(x.analysis_deadline_at)}.` : ''} Se for recusada, o valor volta para você.</Muted>
            </View>
          ))}
        </Card>
      )}
    </>
  )
}
