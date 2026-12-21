export const ALL_CATEGORIES = 'ALL'

export interface NotificationFilter {
  category: string
  unreadOnly: boolean
}

type Filterable = { category: string; read: boolean }

/** Categories present in the list, in order of first appearance. */
export function presentCategories(items: Pick<Filterable, 'category'>[]): string[] {
  return [...new Set(items.map((n) => n.category))]
}

/** Category and "only unread" combine with AND. An unknown category matches nothing. */
export function filterNotifications<T extends Filterable>(items: T[], filter: NotificationFilter): T[] {
  return items.filter(
    (n) => (filter.category === ALL_CATEGORIES || n.category === filter.category) && (!filter.unreadOnly || !n.read),
  )
}
