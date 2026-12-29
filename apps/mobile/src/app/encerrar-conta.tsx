import {
  closureBlockerText,
  closureWillCancelItems,
  createSubmissionKey,
  errorMessage,
  isDefinitiveClosureError,
  type ClosureCheck,
} from '@bank/core'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { router, type Href } from 'expo-router'
import { CheckCircle2, DoorClosed, LogOut, RefreshCw } from 'lucide-react-native'
import { useRef, useState } from 'react'
import { useStepUp } from '../components/StepUp'
import { Button, Card, Field, Loading, Muted, Notice, Row, Screen } from '../components/ui'
import { api } from '../lib/client'
import { signOut } from '../lib/push'
import { useAccount } from '../lib/queries'

/** Closing the account: what is in the way, what will be cancelled, then step-up auth. */
export default function CloseAccount() {
  const qc = useQueryClient()
  const account = useAccount()
  const { confirm, modal } = useStepUp()
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const [closed, setClosed] = useState(false)
  const submissionKey = useRef(createSubmissionKey())

  const check = useQuery({
    queryKey: ['closure-eligibility', account?.id],
    enabled: account?.status === 'ACTIVE' && !closed,
    queryFn: () => api<ClosureCheck>('GET', '/v1/accounts/me/closure-eligibility'),
  })

  const close = useMutation({
    mutationFn: async () => {
      const stepUp = await confirm()
      const idempotent = submissionKey.current.forSubmission(`${account?.id ?? 'me'}:${reason.trim()}`)
      return api('POST', '/v1/accounts/me/close', { body: { reason }, stepUp, idempotent })
    },
    onSuccess: () => {
      submissionKey.current.reset()
      setError('')
      setClosed(true)
      qc.invalidateQueries()
    },
    onError: (e) => {
      if (e instanceof Error && e.message === 'cancelled') return
      if (isDefinitiveClosureError(e)) submissionKey.current.reset()
      setError(errorMessage(e))
      void check.refetch()
    },
  })

  if (closed) {
    return (
      <Screen>
        <Card title="Conta encerrada" icon={CheckCircle2}>
          <Muted>
            Sua conta foi encerrada e sua sessão será finalizada. Seus cartões foram cancelados e suas chaves Pix, removidas.
          </Muted>
          <Button title="Ir para o login" icon={LogOut} onPress={() => { void signOut() }} />
        </Card>
      </Screen>
    )
  }

  if (!account || check.isLoading) return <Screen><Loading /></Screen>

  if (check.isError || !check.data) {
    return (
      <Screen>
        <Card title="Encerrar conta" icon={DoorClosed}>
          <Notice>{check.isError ? errorMessage(check.error) : 'Nenhuma conta ativa para encerrar.'}</Notice>
          <Button title="Tentar de novo" variant="secondary" icon={RefreshCw} onPress={() => { void check.refetch() }} />
        </Card>
      </Screen>
    )
  }

  const c = check.data
  const cancels = closureWillCancelItems(c.will_cancel)

  return (
    <Screen>
      <Muted>Você pode encerrar sua conta quando quiser. O extrato e os comprovantes continuam disponíveis.</Muted>
      {c.blockers.length > 0 ? (
        <Card title="Antes de encerrar, resolva" icon={DoorClosed}>
          {c.blockers.map((b) => {
            const t = closureBlockerText(b)
            return (
              <Row
                key={b.code}
                title={t.title}
                subtitle={t.action}
                onPress={t.route ? () => router.push(t.route as Href) : undefined}
              />
            )
          })}
          <Button
            title="Verificar novamente"
            variant="secondary"
            icon={RefreshCw}
            loading={check.isFetching}
            onPress={() => { void check.refetch() }}
          />
        </Card>
      ) : (
        <Card title="Encerrar conta" icon={DoorClosed}>
          <Muted>Seus cartões serão cancelados e suas chaves Pix, removidas.</Muted>
          {cancels.length > 0 && <Muted>Também cancelamos: {cancels.join(', ')}.</Muted>}
          <Muted>Não dá para desfazer; você pode abrir uma conta nova depois.</Muted>
          <Field label="Por que você está saindo? (opcional)" maxLength={200} value={reason} onChangeText={setReason} />
          <Notice>{error}</Notice>
          <Button
            title={close.isPending ? 'Enviando…' : error ? 'Tentar de novo' : 'Encerrar definitivamente'}
            variant="danger"
            loading={close.isPending}
            onPress={() => { setError(''); close.mutate() }}
          />
        </Card>
      )}
      {modal}
    </Screen>
  )
}
