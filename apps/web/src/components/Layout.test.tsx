import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { afterEach, describe, expect, it } from 'vitest'
import { ThemeContext, type ThemeMode } from '../app/contexts'
import { Layout, MorePage } from './Layout'
import { ThemeSwitch } from './ThemeSwitch'

function renderWithShell(unreadCount: number, initialPath = '/') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData(['notifications', 'unread'], unreadCount)
  qc.setQueryData(['account'], { holder_name: 'Ana Silva', branch: '0001', number: '12345-6' })

  function Wrapper() {
    const [mode, setMode] = useState<ThemeMode>('system')
    return (
      <QueryClientProvider client={qc}>
        <ThemeContext.Provider value={[mode, setMode]}>
          <MemoryRouter initialEntries={[initialPath]}>
            <Routes>
              <Route element={<Layout />}>
                <Route path="/" element={<div>Início</div>} />
                <Route path="/mais" element={<MorePage />} />
                <Route path="/notificacoes" element={<div>Notificações</div>} />
              </Route>
            </Routes>
          </MemoryRouter>
        </ThemeContext.Provider>
      </QueryClientProvider>
    )
  }

  return render(<Wrapper />)
}

describe('Layout & MorePage', () => {
  afterEach(() => {
    cleanup()
  })
  it('exposes navigation landmarks and caps unread notification badges at 99+', () => {
    renderWithShell(120, '/mais')

    expect(screen.getByRole('navigation', { name: 'Principal' })).toBeInTheDocument()
    expect(screen.getByRole('navigation', { name: 'Atalhos' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Notificações (120 não lidas)' })).toBeInTheDocument()
    expect(screen.getAllByText('99+').length).toBeGreaterThanOrEqual(2)
  })

  it('switches theme mode via ThemeSwitch radio buttons', () => {
    function Harness() {
      const [mode, setMode] = useState<ThemeMode>('system')
      return (
        <ThemeContext.Provider value={[mode, setMode]}>
          <ThemeSwitch />
        </ThemeContext.Provider>
      )
    }

    render(<Harness />)
    const darkRadio = screen.getByRole('radio', { name: 'Escuro' })
    expect(darkRadio).toHaveAttribute('type', 'button')
    expect(darkRadio).toHaveAttribute('aria-checked', 'false')

    fireEvent.click(darkRadio)
    expect(darkRadio).toHaveAttribute('aria-checked', 'true')
  })
})
