import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CopyButton } from './CopyButton'

const writeText = vi.fn()

beforeEach(() => {
  writeText.mockReset()
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
})
afterEach(() => { cleanup(); vi.useRealTimers() })

describe('CopyButton', () => {
  it('has an accessible name and copies the value', async () => {
    writeText.mockResolvedValue(undefined)
    render(<CopyButton value="ana@example.com" label="chave Pix ana@example.com" />)
    const btn = screen.getByRole('button', { name: 'Copiar chave Pix ana@example.com' })
    await act(async () => { fireEvent.click(btn) })
    expect(writeText).toHaveBeenCalledWith('ana@example.com')
    expect(screen.getByRole('status')).toHaveTextContent('chave Pix ana@example.com copiado')
    expect(screen.getByText('Copiado!')).toBeInTheDocument()
  })

  it('hides the confirmation after a moment', async () => {
    vi.useFakeTimers()
    writeText.mockResolvedValue(undefined)
    render(<CopyButton value="123" label="conta" />)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Copiar conta' })) })
    expect(screen.getByText('Copiado!')).toBeInTheDocument()
    act(() => { vi.advanceTimersByTime(3000) })
    expect(screen.queryByText('Copiado!')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
  })

  it('announces a clear error when the clipboard is unavailable', async () => {
    writeText.mockRejectedValue(new Error('denied'))
    render(<CopyButton value="123" label="conta" />)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Copiar conta' })) })
    expect(screen.getByRole('status')).toHaveTextContent('Não foi possível copiar conta. Copie manualmente.')
  })
})
