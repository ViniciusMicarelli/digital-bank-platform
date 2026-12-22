import { describe, expect, it } from 'vitest'
import { ALL_CATEGORIES, filterNotifications, presentCategories } from './notification-filter'

const items = [
  { id: 1, category: 'PIX', read: false },
  { id: 2, category: 'PIX', read: true },
  { id: 3, category: 'CARD', read: false },
  { id: 4, category: 'BOLETO', read: true },
]
const ids = (list: { id: number }[]) => list.map((n) => n.id)

describe('notification filter', () => {
  it('returns everything for all categories without the unread toggle', () => {
    expect(ids(filterNotifications(items, { category: ALL_CATEGORIES, unreadOnly: false }))).toEqual([1, 2, 3, 4])
  })
  it('filters by a single category', () => {
    expect(ids(filterNotifications(items, { category: 'PIX', unreadOnly: false }))).toEqual([1, 2])
  })
  it('keeps only unread across categories', () => {
    expect(ids(filterNotifications(items, { category: ALL_CATEGORIES, unreadOnly: true }))).toEqual([1, 3])
  })
  it('combines category and unread with AND', () => {
    expect(ids(filterNotifications(items, { category: 'PIX', unreadOnly: true }))).toEqual([1])
    expect(filterNotifications(items, { category: 'BOLETO', unreadOnly: true })).toEqual([])
  })
  it('handles an empty list', () => {
    expect(filterNotifications([], { category: 'PIX', unreadOnly: true })).toEqual([])
    expect(presentCategories([])).toEqual([])
  })
  it('matches nothing for an unknown category', () => {
    expect(filterNotifications(items, { category: 'NOPE', unreadOnly: false })).toEqual([])
  })
  it('lists only present categories, once, in first-seen order', () => {
    expect(presentCategories(items)).toEqual(['PIX', 'CARD', 'BOLETO'])
  })
})
