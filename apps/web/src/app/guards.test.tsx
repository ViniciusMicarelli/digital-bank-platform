import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SessionProvider } from './session'
import { SignedIn, SignedOut } from './guards'
import { client, net } from '../lib/api'

vi.mock('./live', () => ({ LiveNotifications: ({ children }: { children: React.ReactNode }) => <>{children}</> }))

function Where() {
  const l = useLocation()
  return <p data-testid="where">{l.pathname + l.search}</p>
}

function renderAt(path: string) {
  return render(
    <SessionProvider>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route element={<SignedOut />}><Route path="/entrar" element={<Where />} /></Route>
          <Route element={<SignedIn />}><Route path="/pix" element={<><h1>Pix</h1><Where /></>} /></Route>
        </Routes>
      </MemoryRouter>
    </SessionProvider>,
  )
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status })

beforeEach(() => client.restore(null))
afterEach(() => {
  cleanup()
  net.fetch = undefined
})

describe('session guards', () => {
  it('a signed-out visitor goes to the login and the route is kept', () => {
    renderAt('/pix?aba=chaves')
    expect(screen.getByTestId('where').textContent).toBe(`/entrar?voltar=${encodeURIComponent('/pix?aba=chaves')}`)
  })

  it('a 401 on any call clears the session and shows the login within 1 s, keeping the return route', async () => {
    client.restore('r1')
    net.fetch = async (input) => (String(input).endsWith('/v1/auth/refresh') ? json(200, { access_token: 'a2', refresh_token: 'r2' }) : json(401, { error: { code: 'UNAUTHENTICATED' } }))
    renderAt('/pix?aba=historico')
    expect(screen.getByRole('heading', { name: 'Pix' })).toBeInTheDocument()
    const started = Date.now()
    await expect(client.api('GET', '/v1/accounts')).rejects.toMatchObject({ status: 401 })
    await waitFor(() => expect(screen.getByTestId('where').textContent).toBe(`/entrar?voltar=${encodeURIComponent('/pix?aba=historico')}`), { timeout: 1000 })
    expect(Date.now() - started).toBeLessThan(1000)
    expect(client.hasSession()).toBe(false)
  })

  it('a signed-in person on the login page goes to the saved route', () => {
    client.restore('r1')
    renderAt(`/entrar?voltar=${encodeURIComponent('/pix')}`)
    expect(screen.getByTestId('where').textContent).toBe('/pix')
  })
})
