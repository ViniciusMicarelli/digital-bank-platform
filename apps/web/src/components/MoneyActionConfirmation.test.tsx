import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { MoneyActionConfirmation } from './MoneyActionConfirmation'

function Harness({ onConfirm, onCancel }: { onConfirm: () => Promise<unknown>; onCancel?: () => void }) {
  const [open, setOpen] = useState(true)
  return (
    <MoneyActionConfirmation
      open={open}
      title="Confirmar Pix"
      details={[{ label: 'Valor', value: 'R$ 12,00' }, { label: 'Destino', value: 'Ana Souza' }]}
      pending={false}
      onCancel={() => { onCancel?.(); setOpen(false) }}
      onConfirm={onConfirm}
    />
  )
}

describe('MoneyActionConfirmation', () => {
  it('shows a summary and lets the user cancel without submitting', () => {
    const onConfirm = vi.fn(async () => undefined)
    const onCancel = vi.fn()
    render(<Harness onConfirm={onConfirm} onCancel={onCancel} />)

    expect(screen.getByRole('dialog', { name: 'Confirmar Pix' })).toBeVisible()
    expect(screen.getByText('R$ 12,00')).toBeVisible()
    expect(screen.getByText('Ana Souza')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Cancelar' }))

    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(onConfirm).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog', { name: 'Confirmar Pix' })).not.toBeInTheDocument()
  })

  it('blocks double submits while the first confirmation is still running', async () => {
    let finish!: () => void
    const onConfirm = vi.fn(() => new Promise<void>((resolve) => { finish = resolve }))
    render(<Harness onConfirm={onConfirm} />)
    const button = screen.getByRole('button', { name: 'Confirmar' })

    fireEvent.click(button)
    fireEvent.click(button)
    expect(onConfirm).toHaveBeenCalledTimes(1)
    finish()

    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Confirmar Pix' })).not.toBeInTheDocument())
  })
})
