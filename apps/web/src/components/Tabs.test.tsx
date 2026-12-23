import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { tabButtonId } from '../lib/tabs'
import { Tabs } from './ui'

afterEach(cleanup)

const tabs: [string, string][] = [['a', 'Alfa'], ['b', 'Beta'], ['c', 'Gama']]

function indexes() {
  return screen.getAllByRole('tab').map((t) => t.getAttribute('tabindex'))
}

describe('Tabs', () => {
  it('exactly one tab has tabIndex 0 and it is the selected one', () => {
    render(<Tabs value="b" onChange={() => {}} tabs={tabs} />)
    expect(indexes()).toEqual(['-1', '0', '-1'])
    expect(screen.getByRole('tab', { name: 'Beta' })).toHaveAttribute('aria-selected', 'true')
  })

  it('a value that is not a tab falls back to the first tab (one tabIndex 0, one selected)', () => {
    render(<Tabs value="nope" onChange={() => {}} tabs={tabs} />)
    expect(indexes()).toEqual(['0', '-1', '-1'])
    expect(screen.getAllByRole('tab', { selected: true }).map((t) => t.textContent)).toEqual(['Alfa'])
  })

  it('an empty value also falls back to the first tab', () => {
    render(<Tabs value="" onChange={() => {}} tabs={tabs} />)
    expect(indexes()).toEqual(['0', '-1', '-1'])
  })

  it('every tab points at an existing tabpanel that is named by the selected tab', () => {
    render(
      <>
        <Tabs value="c" onChange={() => {}} tabs={tabs} panelId="panel" />
        <div role="tabpanel" id="panel" aria-labelledby={tabButtonId('panel', 'c')}>conteúdo</div>
      </>,
    )
    const panel = screen.getByRole('tabpanel')
    for (const tab of screen.getAllByRole('tab')) expect(tab).toHaveAttribute('aria-controls', panel.id)
    const label = document.getElementById(panel.getAttribute('aria-labelledby')!)
    expect(label).toBe(screen.getByRole('tab', { name: 'Gama' }))
  })

  it('without panelId no aria-controls is set (never a dangling reference)', () => {
    render(<Tabs value="a" onChange={() => {}} tabs={tabs} />)
    for (const tab of screen.getAllByRole('tab')) expect(tab).not.toHaveAttribute('aria-controls')
  })

  it('keyboard: arrows wrap, Home and End jump, and the focus follows (kept from #37)', () => {
    const onChange = vi.fn()
    render(<Tabs value="a" onChange={onChange} tabs={tabs} />)
    const list = screen.getByRole('tablist')
    fireEvent.keyDown(list, { key: 'ArrowRight' })
    expect(onChange).toHaveBeenLastCalledWith('b')
    expect(screen.getByRole('tab', { name: 'Beta' })).toHaveFocus()
    fireEvent.keyDown(list, { key: 'ArrowLeft' })
    expect(onChange).toHaveBeenLastCalledWith('c')
    fireEvent.keyDown(list, { key: 'End' })
    expect(onChange).toHaveBeenLastCalledWith('c')
    fireEvent.keyDown(list, { key: 'Home' })
    expect(onChange).toHaveBeenLastCalledWith('a')
  })

  it('keyboard moves from the first tab when the value is invalid', () => {
    const onChange = vi.fn()
    render(<Tabs value="nope" onChange={onChange} tabs={tabs} />)
    fireEvent.keyDown(screen.getByRole('tablist'), { key: 'ArrowRight' })
    expect(onChange).toHaveBeenLastCalledWith('b')
  })
})
