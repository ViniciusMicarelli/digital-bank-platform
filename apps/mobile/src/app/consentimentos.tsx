import { errorMessage } from '@bank/core'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, History, Plus, Share2, ShieldAlert, XCircle } from 'lucide-react-native'
import { useState } from 'react'
import { KeyboardAvoidingView, Modal, Platform, Pressable, ScrollView, StyleSheet, View } from 'react-native'
import { useStepUp } from '../components/StepUp'
import { Button, Card, Field, Loading, Muted, Notice, Screen, Txt } from '../components/ui'
import {
  EVENT_LABELS,
  fetchConsentApps,
  fetchConsentEvents,
  fetchConsents,
  filterConsents,
  grantConsent,
  revokeConsent,
  SCOPE_LABELS,
  STATUS_META,
  validateGrantInput,
  type Consent,
  type ConsentFilter,
  type ConsentScope,
} from '../lib/consents'
import { useAccounts } from '../lib/queries'
import { font, useTheme } from '../lib/theme'

const FILTERS: { id: ConsentFilter; label: string }[] = [
  { id: 'ALL', label: 'Todos' },
  { id: 'ACTIVE', label: 'Ativos' },
  { id: 'REVOKED', label: 'Revogados' },
  { id: 'EXPIRED', label: 'Expirados' },
]

function shortDate(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleDateString('pt-BR')
}

export default function ConsentsScreen() {
  const { c } = useTheme()
  const qc = useQueryClient()
  const { confirm, modal: stepUpModal } = useStepUp()
  const accounts = useAccounts().data ?? []
  const [filter, setFilter] = useState<ConsentFilter>('ALL')
  const [grantOpen, setGrantOpen] = useState(false)
  const [selectedAppId, setSelectedAppId] = useState('')
  const [selectedAccountId, setSelectedAccountId] = useState('')
  const [scopes, setScopes] = useState<ConsentScope[] | null>(null)
  const [days, setDays] = useState('30')
  const [grantError, setGrantError] = useState('')
  const [createdToken, setCreatedToken] = useState<string | null>(null)
  const [revokeTarget, setRevokeTarget] = useState<Consent | null>(null)
  const [eventsTarget, setEventsTarget] = useState<Consent | null>(null)
  const [actionError, setActionError] = useState('')

  const consentsQuery = useQuery({ queryKey: ['consents'], queryFn: fetchConsents })
  const appsQuery = useQuery({ queryKey: ['consent-apps'], enabled: grantOpen, queryFn: fetchConsentApps })
  const eventsQuery = useQuery({
    queryKey: ['consent-events', eventsTarget?.id],
    enabled: !!eventsTarget,
    queryFn: () => fetchConsentEvents(eventsTarget!.id),
  })

  const apps = appsQuery.data ?? []
  const currentApp = apps.find((a) => a.id === selectedAppId) ?? apps[0]
  const activeAccounts = accounts.filter((a) => a.status === 'ACTIVE')
  const currentAccountId = selectedAccountId || activeAccounts[0]?.id || accounts[0]?.id || ''
  const availableScopes = currentApp?.scopes ?? []
  const effectiveScopes = scopes === null ? availableScopes : scopes.filter((s) => availableScopes.includes(s))

  const grantMutation = useMutation({
    mutationFn: async () => {
      const input = {
        appId: currentApp?.id ?? '',
        accountId: currentAccountId,
        scopes: effectiveScopes,
        expiresInDays: Number(days),
      }
      const validationErr = validateGrantInput(input)
      if (validationErr) throw new Error(validationErr)
      const stepUp = await confirm()
      return grantConsent(input, stepUp)
    },
    onSuccess: (created) => {
      setGrantOpen(false)
      setGrantError('')
      setScopes(null)
      setCreatedToken(created.token ?? null)
      void qc.invalidateQueries({ queryKey: ['consents'] })
    },
    onError: (e) => {
      if (e instanceof Error && e.message === 'cancelled') return
      setGrantError(e instanceof Error && !('status' in e) ? e.message : errorMessage(e))
    },
  })

  const revokeMutation = useMutation({
    mutationFn: (id: string) => revokeConsent(id),
    onSuccess: () => {
      setRevokeTarget(null)
      setActionError('')
      void qc.invalidateQueries({ queryKey: ['consents'] })
    },
    onError: (e) => setActionError(errorMessage(e)),
  })

  const all = consentsQuery.data ?? []
  const shown = filterConsents(all, filter)

  const toggleScope = (scope: ConsentScope) => {
    const next = effectiveScopes.includes(scope)
      ? effectiveScopes.filter((s) => s !== scope)
      : [...effectiveScopes, scope]
    setScopes(next)
  }

  return (
    <KeyboardAvoidingView behavior={Platform.OS === 'ios' ? 'padding' : undefined} style={{ flex: 1 }}>
      <Screen title="Consentimentos">
        <Notice tone="amber">Ambiente simulado: não representa Open Finance Brasil real.</Notice>

        {createdToken && (
          <Card>
            <Txt style={{ fontFamily: font.semibold }}>Consentimento autorizado (simulado)</Txt>
            <Muted>Token de leitura gerado: {createdToken}</Muted>
            <Button title="Fechar aviso" variant="ghost" onPress={() => setCreatedToken(null)} />
          </Card>
        )}

        {!grantOpen ? (
          <Button
            title="Compartilhar dados"
            icon={Plus}
            onPress={() => {
              setGrantError('')
              setScopes(null)
              setGrantOpen(true)
            }}
          />
        ) : (
          <Card title="Compartilhar dados (simulado)">
            {appsQuery.isLoading ? (
              <Loading />
            ) : appsQuery.isError ? (
              <>
                <Notice>Não foi possível carregar os aplicativos simulados.</Notice>
                <Button title="Fechar" variant="ghost" onPress={() => setGrantOpen(false)} />
              </>
            ) : (
              <ScrollView nestedScrollEnabled style={{ maxHeight: 420 }} contentContainerStyle={{ gap: 10 }}>
                <View style={st.infoBox}>
                  <ShieldAlert size={16} color={c.brand} />
                  <Txt variant="caption" tone="muted" style={{ flex: 1 }}>
                    O aplicativo só lerá as permissões escolhidas até expirar ou ser revogado.
                  </Txt>
                </View>

                <Txt variant="caption" style={{ fontFamily: font.semibold }}>Aplicativo</Txt>
                <View style={st.filters}>
                  {apps.map((a) => {
                    const selected = a.id === currentApp?.id
                    return (
                      <Pressable
                        key={a.id}
                        onPress={() => {
                          setSelectedAppId(a.id)
                          setScopes(null)
                        }}
                        style={[st.chip, { backgroundColor: selected ? c.brand : c.surface2, borderColor: selected ? c.brand : c.line }]}
                      >
                        <Txt variant="caption" style={{ color: selected ? c.brandFg : c.fg }}>{a.name}</Txt>
                      </Pressable>
                    )
                  })}
                </View>

                {accounts.length > 0 && (
                  <>
                    <Txt variant="caption" style={{ fontFamily: font.semibold }}>Conta</Txt>
                    <View style={st.filters}>
                      {accounts.map((acc) => {
                        const selected = acc.id === currentAccountId
                        return (
                          <Pressable
                            key={acc.id}
                            onPress={() => setSelectedAccountId(acc.id)}
                            style={[st.chip, { backgroundColor: selected ? c.brand : c.surface2, borderColor: selected ? c.brand : c.line }]}
                          >
                            <Txt variant="caption" style={{ color: selected ? c.brandFg : c.fg }}>
                              Ag {acc.branch} · {acc.number}
                            </Txt>
                          </Pressable>
                        )
                      })}
                    </View>
                  </>
                )}

                <Txt variant="caption" style={{ fontFamily: font.semibold }}>Permissões</Txt>
                <View style={{ gap: 6 }}>
                  {availableScopes.map((s) => {
                    const checked = effectiveScopes.includes(s)
                    return (
                      <Pressable
                        key={s}
                        onPress={() => toggleScope(s)}
                        style={[st.scopeRow, { backgroundColor: c.surface2, borderColor: checked ? c.brand : c.line }]}
                      >
                        <Check size={16} color={checked ? c.brand : c.subtle} />
                        <Txt variant="caption">{SCOPE_LABELS[s] ?? s}</Txt>
                      </Pressable>
                    )
                  })}
                </View>

                <Field label="Prazo (1 a 90 dias)" keyboardType="numeric" value={days} onChangeText={setDays} />
                <Notice>{grantError}</Notice>
                <Button title="Autorizar" loading={grantMutation.isPending} onPress={() => grantMutation.mutate()} />
                <Button title="Cancelar" variant="ghost" onPress={() => setGrantOpen(false)} />
              </ScrollView>
            )}
          </Card>
        )}

        <View style={st.filters}>
          {FILTERS.map((f) => {
            const active = filter === f.id
            return (
              <Pressable
                key={f.id}
                onPress={() => setFilter(f.id)}
                accessibilityRole="button"
                accessibilityState={{ selected: active }}
                style={[
                  st.chip,
                  {
                    backgroundColor: active ? c.brand : c.surface2,
                    borderColor: active ? c.brand : c.line,
                  },
                ]}
              >
                <Txt variant="caption" style={{ color: active ? c.brandFg : c.fg, fontFamily: font.semibold }}>
                  {f.label}
                </Txt>
              </Pressable>
            )
          })}
        </View>

        <Notice>{actionError}</Notice>

        {consentsQuery.isLoading ? (
          <Loading />
        ) : consentsQuery.isError ? (
          <Card>
            <Notice>Não foi possível carregar os consentimentos.</Notice>
            <Button title="Tentar de novo" variant="secondary" onPress={() => void consentsQuery.refetch()} />
          </Card>
        ) : shown.length === 0 ? (
          <Card>
            <View style={st.center}>
              <Share2 size={28} color={c.muted} />
              <Txt style={{ fontFamily: font.semibold }}>Nenhum consentimento encontrado</Txt>
              <Muted>Use Compartilhar dados para autorizar um aplicativo simulado.</Muted>
            </View>
          </Card>
        ) : (
          shown.map((item, i) => {
            const meta = STATUS_META[item.status]
            const pillColor = meta.tone === 'green' ? c.positive : meta.tone === 'red' ? c.danger : c.muted
            return (
              <Card key={item.id} index={i}>
                <View style={st.rowBetween}>
                  <Txt style={{ fontFamily: font.semibold, flex: 1 }}>{item.app.name}</Txt>
                  <View style={[st.statusPill, { borderColor: pillColor }]}>
                    <Txt variant="caption" style={{ color: pillColor, fontFamily: font.semibold }}>{meta.label}</Txt>
                  </View>
                </View>
                <Muted>
                  Permissões: {item.scopes.map((s) => SCOPE_LABELS[s] ?? s).join(', ')}
                </Muted>
                <Txt variant="caption" tone="muted">
                  Criado em {shortDate(item.created_at)} · Expira em {shortDate(item.expires_at)} · Leituras: {item.access_count}
                </Txt>
                <View style={st.actions}>
                  <View style={{ flex: 1 }}>
                    <Button title="Histórico" icon={History} variant="secondary" onPress={() => setEventsTarget(item)} />
                  </View>
                  {item.status === 'ACTIVE' && (
                    <View style={{ flex: 1 }}>
                      <Button
                        title="Revogar"
                        icon={XCircle}
                        variant="danger"
                        onPress={() => {
                          setActionError('')
                          setRevokeTarget(item)
                        }}
                      />
                    </View>
                  )}
                </View>
              </Card>
            )
          })
        )}

        <Modal visible={!!revokeTarget} transparent animationType="slide" onRequestClose={() => setRevokeTarget(null)}>
          <View style={st.backdrop}>
            <View style={[st.sheet, { backgroundColor: c.surface, borderColor: c.line }]} accessibilityViewIsModal>
              <Txt variant="heading" style={{ fontSize: 18 }}>Confirmar revogação</Txt>
              <Muted>
                Ao revogar {revokeTarget?.app.name}, o aplicativo perde o acesso imediatamente.
              </Muted>
              <Notice>{actionError}</Notice>
              <Button
                title="Revogar consentimento"
                variant="danger"
                loading={revokeMutation.isPending}
                onPress={() => revokeTarget && revokeMutation.mutate(revokeTarget.id)}
              />
              <Button title="Cancelar" variant="ghost" onPress={() => setRevokeTarget(null)} />
            </View>
          </View>
        </Modal>

        <Modal visible={!!eventsTarget} transparent animationType="slide" onRequestClose={() => setEventsTarget(null)}>
          <View style={st.backdrop}>
            <View style={[st.sheet, { backgroundColor: c.surface, borderColor: c.line }]} accessibilityViewIsModal>
              <Txt variant="heading" style={{ fontSize: 18 }}>Histórico · {eventsTarget?.app.name}</Txt>
              <ScrollView style={{ maxHeight: 320 }} contentContainerStyle={{ gap: 8 }}>
                {eventsQuery.isLoading ? (
                  <Loading />
                ) : (eventsQuery.data ?? []).length === 0 ? (
                  <Muted>Nenhum evento registrado.</Muted>
                ) : (
                  (eventsQuery.data ?? []).map((ev) => (
                    <View key={ev.seq} style={st.rowBetween}>
                      <Txt variant="caption" style={{ fontFamily: font.semibold }}>{EVENT_LABELS[ev.action]}</Txt>
                      <Txt variant="caption" tone="muted">{shortDate(ev.at)}</Txt>
                    </View>
                  ))
                )}
              </ScrollView>
              <Button title="Fechar" variant="secondary" onPress={() => setEventsTarget(null)} />
            </View>
          </View>
        </Modal>

        {stepUpModal}
      </Screen>
    </KeyboardAvoidingView>
  )
}

const st = StyleSheet.create({
  filters: { flexDirection: 'row', flexWrap: 'wrap', gap: 8 },
  chip: { paddingHorizontal: 12, paddingVertical: 8, borderRadius: 999, borderWidth: 1 },
  rowBetween: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between', gap: 8 },
  actions: { flexDirection: 'row', gap: 10, marginTop: 6 },
  center: { alignItems: 'center', gap: 6, paddingVertical: 12 },
  backdrop: { flex: 1, justifyContent: 'flex-end', backgroundColor: '#00000080' },
  sheet: { borderTopLeftRadius: 28, borderTopRightRadius: 28, padding: 22, paddingBottom: 36, gap: 10, borderWidth: 1 },
  infoBox: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  scopeRow: { flexDirection: 'row', alignItems: 'center', gap: 8, padding: 10, borderRadius: 12, borderWidth: 1 },
  statusPill: { paddingHorizontal: 10, paddingVertical: 4, borderRadius: 999, borderWidth: 1 },
})
