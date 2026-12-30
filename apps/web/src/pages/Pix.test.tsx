import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@bank/core'
import * as actionTiming from '../lib/actionTiming'
import { PixPage } from './Pix'

const mockApi = vi.fn()
const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
const restoreClipboard = () => {
  if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
  else delete (navigator as { clipboard?: unknown }).clipboard
}

vi.mock('qrcode', () => ({
  default: { toDataURL: vi.fn().mockResolvedValue('data:image/png;base64,QR_CODE_DATA') },
}))
vi.mock('../lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api')>()
  return { ...actual, api: (...args: unknown[]) => mockApi(...args) }
})
vi.mock('../app/queries', () => ({ useAccount: () => ({ id: 'acc-1', status: 'ACTIVE' }) }))

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.search}</output>
}

function renderAt(url: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[url]}><PixPage /><Where /></MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  mockApi.mockReset()
  mockApi.mockResolvedValue({ keys: [], transfers: [], contestations: [], contacts: [] })
})
afterEach(cleanup)

describe('PixPage tabs (?aba=)', () => {
  it('an invalid ?aba= falls to the first tab and the URL is rewritten', async () => {
    renderAt('/pix?aba=invalida')
    const first = await screen.findByRole('tab', { name: 'Enviar' })
    expect(first).toHaveAttribute('aria-selected', 'true')
    expect(screen.getAllByRole('tab', { selected: true })).toHaveLength(1)
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('?aba=enviar'))
  })

  it('a missing ?aba= also opens the first tab', async () => {
    renderAt('/pix')
    expect(await screen.findByRole('tab', { name: 'Enviar', selected: true })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('?aba=enviar'))
  })

  it('a valid ?aba= is kept', async () => {
    renderAt('/pix?aba=historico')
    expect(await screen.findByRole('tab', { name: 'Histórico', selected: true })).toBeInTheDocument()
    expect(screen.getByTestId('where')).toHaveTextContent('?aba=historico')
  })

  it.each(['invalida', 'enviar', 'chaves', 'contestacoes'])('with ?aba=%s exactly one tab has tabIndex 0', async (aba) => {
    renderAt(`/pix?aba=${aba}`)
    await screen.findAllByRole('tab')
    const zero = screen.getAllByRole('tab').filter((t) => t.getAttribute('tabindex') === '0')
    expect(zero).toHaveLength(1)
    expect(zero[0]).toHaveAttribute('aria-selected', 'true')
  })

  it.each(['invalida', 'cobrar', 'contestacoes'])('with ?aba=%s every tab controls an existing tabpanel named by the selected tab', async (aba) => {
    renderAt(`/pix?aba=${aba}`)
    const tabs = await screen.findAllByRole('tab')
    const panel = screen.getByRole('tabpanel')
    expect(document.querySelectorAll('[role="tabpanel"]')).toHaveLength(1)
    for (const tab of tabs) expect(document.getElementById(tab.getAttribute('aria-controls')!)).toBe(panel)
    const selected = screen.getByRole('tab', { selected: true })
    expect(panel).toHaveAttribute('aria-labelledby', selected.id)
    expect(panel).toHaveAccessibleName(selected.textContent!)
  })

  it('regression of panelId: the tabs point at the "pix-tabpanel" id, each tab has its own id and the panel is labelled by the selected one', async () => {
    renderAt('/pix?aba=chaves')
    const tabs = await screen.findAllByRole('tab')
    const panel = screen.getByRole('tabpanel')
    expect(panel.id).toBe('pix-tabpanel')
    for (const tab of tabs) expect(tab).toHaveAttribute('aria-controls', 'pix-tabpanel')
    expect(tabs.map((t) => t.id)).toEqual(['enviar', 'cobrar', 'pagar', 'chaves', 'historico', 'contestacoes'].map((id) => `pix-tabpanel-tab-${id}`))
    expect(panel).toHaveAttribute('aria-labelledby', 'pix-tabpanel-tab-chaves')
  })

  it('changing tab keeps the wiring, moves aria-labelledby and keeps the other URL parameters (mergeParams)', async () => {
    renderAt('/pix?aba=enviar&ref=campanha')
    fireEvent.click(await screen.findByRole('tab', { name: 'Histórico' }))
    await waitFor(() => expect(screen.getByRole('tab', { name: 'Histórico', selected: true })).toBeInTheDocument())
    expect(screen.getByTestId('where').textContent).toContain('aba=historico')
    expect(screen.getByTestId('where').textContent).toContain('ref=campanha')
    const panel = screen.getByRole('tabpanel')
    expect(document.querySelectorAll('[role="tabpanel"]')).toHaveLength(1)
    expect(panel).toHaveAttribute('aria-labelledby', 'pix-tabpanel-tab-historico')
    for (const tab of screen.getAllByRole('tab')) expect(tab).toHaveAttribute('aria-controls', panel.id)
  })

  it('clicking and the arrow keys change the tab and keep one tabIndex 0 (keyboard of #37)', async () => {
    renderAt('/pix?aba=invalida')
    const first = await screen.findByRole('tab', { name: 'Enviar' })
    first.focus()
    fireEvent.keyDown(screen.getByRole('tablist'), { key: 'ArrowRight' })
    await waitFor(() => expect(screen.getByRole('tab', { name: 'Cobrar', selected: true })).toHaveFocus())
    expect(screen.getByTestId('where')).toHaveTextContent('?aba=cobrar')
    expect(screen.getAllByRole('tab').filter((t) => t.getAttribute('tabindex') === '0')).toHaveLength(1)
    fireEvent.keyDown(screen.getByRole('tablist'), { key: 'End' })
    await waitFor(() => expect(screen.getByRole('tab', { name: 'Contestações', selected: true })).toHaveFocus())
  })
})

describe('PixPage dynamic QR Code flows', () => {
  it('Cobrar com QR Code generates a dynamic QR code with description and expiry', async () => {
    mockApi.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v1/accounts/acc-1/pix/keys') {
        return { keys: [{ id: 'k-1', type: 'EMAIL', value: 'bruno@example.com' }] }
      }
      if (method === 'POST' && path === '/v1/accounts/acc-1/pix/qr-codes') {
        return { txid: 'TXID12345', payload: '000201PIX_PAYLOAD', expires_at: '2026-12-26T20:00:00Z' }
      }
      return { keys: [], transfers: [], contestations: [], contacts: [] }
    })

    renderAt('/pix?aba=cobrar')
    expect(await screen.findByLabelText(/Valor \(opcional\)/)).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(/Valor \(opcional\)/), { target: { value: '12,50' } })
    fireEvent.change(screen.getByLabelText(/Descrição \(opcional\)/), { target: { value: 'Pedido DB55' } })
    fireEvent.click(screen.getByRole('button', { name: 'Gerar QR Code' }))

    const qrImg = await screen.findByAltText('QR Code Pix')
    expect(qrImg).toHaveAttribute('src', 'data:image/png;base64,QR_CODE_DATA')
    expect(screen.getByRole('button', { name: 'Copiar Pix copia e cola' })).toBeInTheDocument()

    expect(mockApi).toHaveBeenCalledWith('POST', '/v1/accounts/acc-1/pix/qr-codes', {
      body: {
        key: 'bruno@example.com',
        amount: '12.50',
        description: 'Pedido DB55',
        one_time: true,
        dynamic: true,
        expires_in_seconds: 3600,
      },
    })
  })

  it('Pagar QR Code decodes, previews receiver/value, confirms with unique idempotency key and min feedback duration', async () => {
    const timingSpy = vi.spyOn(actionTiming, 'withMinDuration').mockImplementation(async (op) => op)
    const idemKeys: string[] = []
    let failOnce = true

    mockApi.mockImplementation(async (method: string, path: string, opts?: { idempotent?: string }) => {
      if (method === 'POST' && path === '/v1/pix/qr-codes/decode') {
        return {
          key: 'bruno@example.com',
          receiver: { name: 'Bruno Lima', document: '***.444.777-**', bank: 'Digital Bank' },
          amount: { amount: '12.50', currency: 'BRL' },
          txid: 'TXID12345',
          description: 'Pedido DB55',
          one_time: true,
          issued_here: true,
        }
      }
      if (method === 'POST' && path === '/v1/accounts/acc-1/pix/qr-payments') {
        idemKeys.push(opts?.idempotent ?? '')
        if (failOnce) {
          failOnce = false
          throw new ApiError(409, 'IN_PROGRESS', 'Ainda processando')
        }
        return {
          id: 'tr-1',
          status: 'COMPLETED',
          amount: { amount: '12.50', currency: 'BRL' },
          counterparty: { name: 'Bruno Lima', document: '***.444.777-**', bank: 'Digital Bank' },
          created_at: '2026-12-26T18:00:00Z',
        }
      }
      return { keys: [], transfers: [], contestations: [], contacts: [] }
    })

    renderAt('/pix?aba=pagar')
    fireEvent.change(await screen.findByLabelText('Pix copia e cola'), { target: { value: '  000201PIX_PAYLOAD  ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Ler código' }))

    expect(await screen.findByText('Bruno Lima')).toBeInTheDocument()
    expect(screen.getByText('***.444.777-** · Digital Bank')).toBeInTheDocument()
    expect(screen.getByText('Pedido DB55')).toBeInTheDocument()
    expect(screen.getByText('Uso único')).toBeInTheDocument()
    expect(screen.getByText('R$ 12,50')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Pagar' }))
    const dialog = await screen.findByRole('dialog', { name: 'Confirmar pagamento Pix' })
    fireEvent.click(within(dialog).getByRole('button', { name: /^Confirmar$/ }))

    // First attempt fails with IN_PROGRESS; retry preserves the same idempotency key.
    await within(dialog).findByText('Ainda processando. Tente de novo em instantes.')
    fireEvent.click(within(dialog).getByRole('button', { name: /^Tentar de novo$/ }))

    expect(await screen.findByText('QR Code pago')).toBeInTheDocument()
    expect(idemKeys).toHaveLength(2)
    expect(idemKeys[0]).toBeTruthy()
    expect(idemKeys[0]).toBe(idemKeys[1])
    expect(timingSpy).toHaveBeenCalled()
    timingSpy.mockRestore()
  })

  it('Pagar QR Code shows error when QR code is unavailable (422 QR_CODE_UNAVAILABLE)', async () => {
    mockApi.mockImplementation(async (method: string, path: string) => {
      if (method === 'POST' && path === '/v1/pix/qr-codes/decode') {
        throw new ApiError(422, 'QR_CODE_UNAVAILABLE', 'Unavailable')
      }
      return { keys: [], transfers: [], contestations: [], contacts: [] }
    })

    renderAt('/pix?aba=pagar')
    fireEvent.change(await screen.findByLabelText('Pix copia e cola'), { target: { value: '000201EXPIRED' } })
    fireEvent.click(screen.getByRole('button', { name: 'Ler código' }))

    expect(await screen.findByText('Este QR Code expirou ou já foi pago.')).toBeInTheDocument()
  })
})

describe('PixPage key copy button', () => {
  afterEach(restoreClipboard)
  it('copies a registered Pix key from the "Minhas chaves" list', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    mockApi.mockImplementation(async (method: string, path: string) => {
      if (method === 'GET' && path === '/v1/accounts/acc-1/pix/keys') {
        return { keys: [{ id: 'k-1', type: 'EMAIL', value: 'bruno@example.com' }] }
      }
      return { keys: [], transfers: [], contestations: [], contacts: [] }
    })
    renderAt('/pix?aba=chaves')
    fireEvent.click(await screen.findByRole('button', { name: 'Copiar chave Pix bruno@example.com' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('bruno@example.com'))
    expect(await screen.findByText('Copiado!')).toBeInTheDocument()
  })
})
