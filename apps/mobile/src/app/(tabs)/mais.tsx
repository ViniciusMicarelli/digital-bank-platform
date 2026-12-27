import { useQuery } from '@tanstack/react-query'
import { router } from 'expo-router'
import { Barcode, Bell, BellRing, ChevronRight, DoorClosed, FileDown, FileText, LogOut, MonitorSmartphone, Palette, PieChart, PiggyBank, Share2, ShieldCheck, Wallet } from 'lucide-react-native'
import { View } from 'react-native'
import { ThemeSwitch } from '../../components/ThemeSwitch'
import { Button, Card, Row, Screen, Txt } from '../../components/ui'
import { api } from '../../lib/client'
import { signOut } from '../../lib/push'
import { useAccount, useProfile } from '../../lib/queries'
import { font, useTheme } from '../../lib/theme'

export default function More() {
  const { c } = useTheme()
  const profile = useProfile().data
  const account = useAccount()
  const unread = useQuery({
    queryKey: ['notifications', 'unread'],
    queryFn: async () => (await api<{ unread_count: number }>('GET', '/v1/notifications?unread=true&limit=1')).unread_count,
  }).data ?? 0
  const chevron = <ChevronRight size={18} color={c.subtle} />
  const initials = (profile?.full_name ?? '').split(' ').filter(Boolean)
  return (
    <Screen title="Mais">
      {profile && (
        <Card>
          <View style={{ flexDirection: 'row', alignItems: 'center', gap: 14 }}>
            <View style={{ width: 56, height: 56, borderRadius: 28, backgroundColor: c.brand, alignItems: 'center', justifyContent: 'center' }}>
              <Txt style={{ color: c.brandFg, fontFamily: font.bold, fontSize: 18 }}>{(initials[0]?.[0] ?? '') + (initials.at(-1)?.[0] ?? '')}</Txt>
            </View>
            <View style={{ flex: 1 }}>
              <Txt variant="heading">{profile.full_name}</Txt>
              <Txt variant="caption" tone="muted">CPF {profile.cpf}{account ? ` · Conta ${account.number}` : ''}</Txt>
            </View>
            <ShieldCheck size={20} color={c.positive} />
          </View>
        </Card>
      )}
      <Card index={1}>
        <Row icon={Bell} tone="brand" title="Notificações" subtitle={unread ? `${unread} não lidas` : 'Tudo lido'} right={chevron} onPress={() => router.push('/notificacoes')} />
        <Row icon={BellRing} tone="brand" title="Notificações push" subtitle="Escolha o que avisar no celular" right={chevron} onPress={() => router.push('/notificacoes-push')} />
        <Row icon={PiggyBank} tone="brand" title="Caixinhas" subtitle="Guardar dinheiro rendendo todo dia" right={chevron} onPress={() => router.push('/caixinhas')} />
        <Row icon={PieChart} tone="credit" title="Gastos" subtitle="Para onde foi o dinheiro no mês" right={chevron} onPress={() => router.push('/gastos')} />
        <Row icon={Barcode} tone="amber" title="Boletos" subtitle="Pagar e agendar contas" right={chevron} onPress={() => router.push('/boletos')} />
        <Row icon={Wallet} tone="credit" title="Crédito" subtitle="Limite e faturas" right={chevron} onPress={() => router.push('/credito')} />
        <Row icon={FileText} tone="brand" title="Informe de rendimentos" subtitle="Para o Imposto de Renda" right={chevron} onPress={() => router.push('/informe')} />
      </Card>
      <Card index={2}>
        <Row icon={MonitorSmartphone} tone="brand" title="Dispositivos conectados" subtitle="Onde sua conta está aberta" right={chevron} onPress={() => router.push('/dispositivos')} />
        <Row icon={Share2} tone="brand" title="Consentimentos" subtitle="Compartilhamento de dados (simulado)" right={chevron} onPress={() => router.push('/consentimentos')} />
        <Row icon={FileDown} tone="brand" title="Seus dados" subtitle="Baixar o que guardamos sobre você" right={chevron} onPress={() => router.push('/meus-dados')} />
        {account?.status === 'ACTIVE' && (
          <Row icon={DoorClosed} tone="red" title="Encerrar conta" subtitle="Ver o que falta e encerrar" right={chevron} onPress={() => router.push('/encerrar-conta')} />
        )}
      </Card>
      <Card title="Aparência" icon={Palette} index={3}>
        <ThemeSwitch />
      </Card>
      <Button title="Sair" icon={LogOut} variant="danger" onPress={() => signOut()} />
    </Screen>
  )
}
