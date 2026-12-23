import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useLiveConnected } from '../app/contexts'
import { ArrowLeftRight, Bell, CheckCheck, CreditCard, FileText, ShieldCheck, Wallet, type LucideIcon } from 'lucide-react'
import { Alert, Badge, Button, Empty, IconTile, Loading, PageTitle, Panel, Tabs, Toggle } from '../components/ui'
import { tabButtonId } from '../lib/tabs'
import { cx, dateTimeBR } from '../lib/format'
import { api } from '../lib/api'
import { ALL_CATEGORIES, filterNotifications, presentCategories } from '../lib/notification-filter'
import type { Notification } from '@bank/core'

const categoryIcons: Record<string, [LucideIcon, 'brand' | 'credit' | 'amber' | 'slate' | 'green']> = {
  PIX: [ArrowLeftRight, 'brand'], TRANSFER: [ArrowLeftRight, 'brand'], CARD: [CreditCard, 'slate'], CREDIT: [Wallet, 'credit'],
  BOLETO: [FileText, 'amber'], ACCOUNT: [ShieldCheck, 'slate'], PROFILE: [ShieldCheck, 'green'],
}

const categories: Record<string, string> = {
  PIX: 'Pix', TRANSFER: 'Transferência', CARD: 'Cartão', CREDIT: 'Crédito', BOLETO: 'Boleto', ACCOUNT: 'Conta', PROFILE: 'Cadastro',
}

const panelId = 'notifications-tabpanel'

export function NotificationsPage() {
  const qc = useQueryClient()
  const live = useLiveConnected()
  const list = useQuery({
    queryKey: ['notifications', 'list'],
    queryFn: () => api<{ notifications: Notification[]; unread_count: number }>('GET', '/v1/notifications?limit=50'),
  })
  const prefs = useQuery({ queryKey: ['notifications', 'prefs'], queryFn: () => api<{ push: boolean; email: boolean }>('GET', '/v1/notifications/preferences') })
  const readAll = useMutation({ mutationFn: () => api('POST', '/v1/notifications/read', { body: {} }), onSuccess: () => qc.invalidateQueries({ queryKey: ['notifications'] }) })
  const save = useMutation({
    mutationFn: (p: { push: boolean; email: boolean }) => api('PUT', '/v1/notifications/preferences', { body: p }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['notifications', 'prefs'] }),
  })
  const [category, setCategory] = useState(ALL_CATEGORIES)
  const [unreadOnly, setUnreadOnly] = useState(false)
  const all = list.data?.notifications ?? []
  const present = presentCategories(all)
  // A category that vanished after a refetch falls back to "Todas".
  const activeCategory = present.includes(category) ? category : ALL_CATEGORIES
  const shown = filterNotifications(all, { category: activeCategory, unreadOnly })
  const filtering = activeCategory !== ALL_CATEGORIES || unreadOnly
  const clearFilters = () => { setCategory(ALL_CATEGORIES); setUnreadOnly(false) }
  return (
    <div className="grid gap-6 lg:grid-cols-3">
      <div className="lg:col-span-2">
        <PageTitle subtitle={live ? 'Chegam aqui na hora em que acontecem.' : 'Reconectando…'}>Notificações</PageTitle>
        <Panel title={list.data ? `${list.data.unread_count} não lidas` : undefined}
          action={list.data?.unread_count ? <Button variant="ghost" size="sm" icon={CheckCheck} loading={readAll.isPending} onClick={() => readAll.mutate()}>Marcar todas como lidas</Button> : undefined}>
          {list.isLoading ? <Loading /> : list.isError && !list.data ? (
            <div className="space-y-3">
              <Alert>Não foi possível carregar as notificações.</Alert>
              <Button variant="secondary" size="sm" loading={list.isFetching} onClick={() => list.refetch()}>Tentar de novo</Button>
            </div>
          ) : !all.length ? <Empty icon={Bell}>Nenhuma notificação ainda.</Empty> : (
            <>
              <div className="mb-4 flex flex-wrap items-center gap-3">
                <div className="min-w-0 max-w-full">
                  <Tabs inline value={activeCategory} onChange={setCategory} panelId={panelId}
                    tabs={[[ALL_CATEGORIES, 'Todas'], ...present.map((c): [string, string] => [c, categories[c] ?? c])]} />
                </div>
                <button type="button" aria-pressed={unreadOnly} onClick={() => setUnreadOnly(!unreadOnly)}
                  className={cx('rounded-full px-3.5 py-2 text-[13px] font-semibold focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand',
                    unreadOnly ? 'bg-brand text-brand-fg' : 'bg-surface-2 text-muted hover:text-fg-2')}>
                  {unreadOnly && <span aria-hidden>✓ </span>}Só não lidas
                </button>
              </div>
              <div role="tabpanel" id={panelId} aria-labelledby={tabButtonId(panelId, activeCategory)}>
              <p aria-live="polite" className="mb-2 text-xs text-muted">
                {shown.length === 1 ? '1 notificação' : `${shown.length} notificações`}{filtering ? ` de ${all.length}` : ''}
              </p>
              {!shown.length ? (
                <div>
                  <Empty icon={Bell}>Nenhuma notificação com esses filtros</Empty>
                  <div className="flex justify-center"><Button variant="secondary" size="sm" onClick={clearFilters}>Limpar filtros</Button></div>
                </div>
              ) : (
            <ul className="-my-1 divide-y divide-line">
              {shown.map((n) => {
                const [Icon, tone] = categoryIcons[n.category] ?? [Bell, 'slate']
                return (
                  <li key={n.id} className="flex gap-3.5 py-3.5">
                    <IconTile icon={Icon} tone={tone} />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <p className={cx('min-w-0 text-sm text-fg', n.read ? 'font-medium' : 'font-semibold')}>{n.title}</p>
                        <Badge>{categories[n.category] ?? n.category}</Badge>
                        {!n.read && <span role="img" aria-label="não lida" className="ml-auto size-2 shrink-0 rounded-full bg-brand" />}
                      </div>
                      <p className="mt-0.5 break-words text-sm text-fg-2">{n.body}</p>
                      <p className="mt-1 text-xs text-subtle">{dateTimeBR(n.occurred_at)}</p>
                    </div>
                  </li>
                )
              })}
            </ul>
              )}
              </div>
            </>
          )}
        </Panel>
      </div>
      <div className="lg:pt-16">
        <Panel title="Como avisar você" icon={Bell}>
          {prefs.data && (
            <div className="divide-y divide-line">
              <Toggle label="Push no celular" checked={prefs.data.push} onChange={(push) => save.mutate({ ...prefs.data!, push })} />
              <Toggle label="E-mail" description="Só o importante: falhas, faturas, segurança." checked={prefs.data.email}
                onChange={(email) => save.mutate({ ...prefs.data!, email })} />
            </div>
          )}
          <p className="mt-3 text-xs text-muted">No app você sempre recebe tudo.</p>
        </Panel>
      </div>
    </div>
  )
}
