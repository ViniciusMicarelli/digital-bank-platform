import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { BellRing } from 'lucide-react-native'
import { useEffect, useState } from 'react'
import { Button, Card, Loading, Muted, Notice, Screen, Toggle } from '../components/ui'
import { enablePush, fetchPushPrefs, pushPermission, savePushPrefs, type PushGroup, type PushPrefs } from '../lib/push'

const groups: [PushGroup, string, string][] = [
  ['transactions', 'Transações', 'Pix, transferências, cartão, créditos e alertas de orçamento.'],
  ['security', 'Segurança', 'Situação da conta e do seu perfil.'],
  ['billing', 'Cobranças', 'Crédito e boletos.'],
]

export default function PushPreferences() {
  const qc = useQueryClient()
  const [permission, setPermission] = useState<Awaited<ReturnType<typeof pushPermission>> | null>(null)
  useEffect(() => { pushPermission().then(setPermission).catch(() => setPermission('denied')) }, [])
  const prefs = useQuery({ queryKey: ['push', 'prefs'], queryFn: fetchPushPrefs })
  const save = useMutation({ mutationFn: savePushPrefs, onSuccess: (p) => qc.setQueryData(['push', 'prefs'], p) })
  const enable = useMutation({
    mutationFn: enablePush,
    onSettled: () => { pushPermission().then(setPermission).catch(() => {}) },
  })
  const result = enable.data
  return (
    <Screen>
      <Card title="Notificações no celular" icon={BellRing}>
        {permission === 'unsupported' ? <Muted>As notificações push só funcionam no app do iPhone ou Android.</Muted> : permission === 'granted' && result?.status !== 'error' ? (
          <Muted>{result?.status === 'enabled' ? 'Pronto: este celular recebe notificações.' : 'Permissão concedida neste celular.'}</Muted>
        ) : (
          <>
            <Muted>Receba avisos no celular. Eles não mostram valores nem dados pessoais: você abre o app para ver os detalhes.</Muted>
            <Button title="Ativar notificações" loading={enable.isPending} onPress={() => enable.mutate()} />
          </>
        )}
        {result?.status === 'denied' && <Notice tone="amber">Permissão negada. Para ativar, libere as notificações do Digital Bank nos ajustes do celular.</Notice>}
        {result?.status === 'error' && <Notice>{`Não foi possível registrar este celular: ${result.message}`}</Notice>}
      </Card>
      <Card title="O que avisar" index={1}>
        {prefs.isLoading ? <Loading /> : prefs.isError || !prefs.data ? <Notice>Não foi possível carregar suas preferências.</Notice> : groups.map(([key, label, description]) => key === 'security' ? (
          // Always on: the API refuses to turn it off, so the value it sends is ignored and never written back.
          <Toggle key={key} label={label} description={`Sempre ativa. ${description}`} value disabled onChange={() => {}} />
        ) : (
          <Toggle key={key} label={label} description={description} value={(prefs.data as PushPrefs)[key]} disabled={save.isPending} onChange={(v) => save.mutate({ [key]: v })} />
        ))}
        {save.isError && <Notice>Não foi possível salvar. Tente de novo.</Notice>}
      </Card>
    </Screen>
  )
}
