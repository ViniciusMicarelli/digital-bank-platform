import { cleanup, render, screen } from '@testing-library/react'
import type { FeedItem } from '@bank/core'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { FeedRow } from './Home'

vi.mock('../app/queries', () => ({ useAccount: () => undefined }))
afterEach(cleanup)

const base = { id: 'i1', type: 'PIX_SENT', direction: 'DEBIT', amount: { amount: '23.90', currency: 'BRL' }, counterparty_name: 'PADARIA SAO JOSE', description: 'Pix', occurred_at: '2026-12-23T08:00:00Z' } as unknown as FeedItem
const norm = (text: string) => text.replace(/\s+/g, ' ').trim()

describe('FeedRow accessible name (label in name, WCAG 2.5.3)', () => {
  it.each([
    ['a debit with a counterparty', base],
    ['a credit', { ...base, direction: 'CREDIT' } as FeedItem],
    ['no counterparty: the description is shown and named', { ...base, counterparty_name: '' } as FeedItem],
    ['neither: the type is shown and named', { ...base, counterparty_name: '', description: '' } as FeedItem],
  ])('%s: the name starts with the visible text and says what the button does', (_label, item) => {
    render(<ul><FeedRow item={item} /></ul>)
    const button = screen.getByRole('button')
    const label = button.getAttribute('aria-label')!
    const visible = norm(button.textContent ?? '')
    expect(visible.length).toBeGreaterThan(5)
    expect(norm(label).startsWith(visible)).toBe(true)
    expect(label.endsWith('Abrir comprovante')).toBe(true)
    expect(screen.getByRole('button', { name: /Abrir comprovante$/ })).toBe(button)
  })
})
