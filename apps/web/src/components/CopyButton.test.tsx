import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CopyButton } from './CopyButton'

const writeText = vi.fn()
const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')

beforeEach(() => {
  writeText.mockReset()
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  if (originalClipboard) Object.defineProperty(navigator, 'clipboard', originalClipboard)
  else delete (navigator as { clipboard?: unknown }).clipboard
})

const click = async (name: string) => { await act(async () => { fireEvent.click(screen.getByRole('button', { name })) }) }
const settle = async (ms: number) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms) }) }

describe('CopyButton', () => {
  it('has an accessible name and copies the value', async () => {
    writeText.mockResolvedValue(undefined)
    render(<CopyButton value="ana@example.com" label="chave Pix ana@example.com" />)
    const btn = screen.getByRole('button', { name: 'Copiar chave Pix ana@example.com' })
    vi.useFakeTimers()
    await act(async () => { fireEvent.click(btn) })
    await settle(60)
    expect(writeText).toHaveBeenCalledWith('ana@example.com')
    expect(screen.getByRole('status')).toHaveTextContent('chave Pix ana@example.com copiado')
    expect(screen.getByText('Copiado!')).toBeInTheDocument()
  })

  it('hides the confirmation after a moment', async () => {
    vi.useFakeTimers()
    writeText.mockResolvedValue(undefined)
    render(<CopyButton value="123" label="conta" />)
    await click('Copiar conta')
    await settle(60)
    expect(screen.getByText('Copiado!')).toBeInTheDocument()
    await settle(2600)
    expect(screen.queryByText('Copiado!')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
  })

  it('shows "Falhou", announces a clear error and hides it on timeout', async () => {
    vi.useFakeTimers()
    writeText.mockRejectedValue(new Error('denied'))
    render(<CopyButton value="123" label="conta" />)
    await click('Copiar conta')
    await settle(60)
    expect(screen.getByRole('status')).toHaveTextContent('Não foi possível copiar conta. Copie manualmente.')
    expect(screen.getByText('Falhou')).toBeInTheDocument()
    await settle(2600)
    expect(screen.queryByText('Falhou')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
  })

  it('fails gracefully when navigator.clipboard is missing', async () => {
    vi.useFakeTimers()
    Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true })
    render(<CopyButton value="123" label="conta" />)
    await click('Copiar conta')
    await settle(60)
    expect(screen.getByText('Falhou')).toBeInTheDocument()
  })

  it('clears the live region and announces again on a second click, restarting the timer', async () => {
    vi.useFakeTimers()
    writeText.mockResolvedValue(undefined)
    render(<CopyButton value="123" label="conta" />)
    const status = screen.getByRole('status')
    await click('Copiar conta')
    await settle(60)
    expect(status).toHaveTextContent('conta copiado')
    await settle(2000)
    await click('Copiar conta')
    expect(status).toBeEmptyDOMElement() // cleared before the new announcement
    await settle(60)
    expect(status).toHaveTextContent('conta copiado') // set again
    await settle(2000) // 2.06s after the second click: first timer would have expired, second has not
    expect(screen.getByText('Copiado!')).toBeInTheDocument()
    await settle(600)
    expect(screen.queryByText('Copiado!')).not.toBeInTheDocument()
  })
})
