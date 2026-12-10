import { useEffect, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { Alert, Button, Modal } from './ui'

export type ConfirmationDetail = { label: string; value: ReactNode }

export function MoneyActionConfirmation({
  open,
  title,
  details,
  pending,
  error,
  confirmLabel = 'Confirmar',
  confirmVariant = 'primary',
  onCancel,
  onConfirm,
}: {
  open: boolean
  title: string
  details: ConfirmationDetail[]
  pending: boolean
  error?: string
  confirmLabel?: string
  confirmVariant?: 'primary' | 'danger'
  onCancel: () => void
  onConfirm: () => Promise<unknown>
}) {
  const submitting = useRef(false)
  const dismissed = useRef(false)
  const cancelRef = useRef<HTMLButtonElement>(null)
  useEffect(() => { if (open) dismissed.current = false }, [open])
  useEffect(() => { if (open) cancelRef.current?.focus() }, [open])

  const dismiss = (afterSuccess = false) => {
    if ((pending && !afterSuccess) || dismissed.current) return
    dismissed.current = true
    onCancel()
  }

  const trapFocus = (event: KeyboardEvent<HTMLDialogElement>) => {
    if (event.key !== 'Tab') return
    const focusable = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('button:not(:disabled)'))
    if (!focusable.length) return
    const first = focusable[0]
    const last = focusable[focusable.length - 1]
    if (event.shiftKey && (document.activeElement === first || !event.currentTarget.contains(document.activeElement))) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && (document.activeElement === last || !event.currentTarget.contains(document.activeElement))) {
      event.preventDefault()
      first.focus()
    }
  }

  const confirm = async () => {
    if (submitting.current || pending) return
    submitting.current = true
    try {
      await onConfirm()
      dismiss(true)
    } catch {
      // The mutation owns the visible error; keep the dialog open for a retry.
    } finally {
      submitting.current = false
    }
  }

  return (
    <Modal
      open={open}
      title={title}
      onClose={() => dismiss()}
      onCancel={(event) => { if (pending) event.preventDefault() }}
      onKeyDown={trapFocus}
    >
      <div className="space-y-4">
        <dl className="divide-y divide-line rounded-2xl bg-surface-2 px-4">
          {details.map(({ label, value }) => (
            <div key={label} className="flex items-start justify-between gap-4 py-3 text-sm">
              <dt className="text-muted">{label}</dt>
              <dd className="text-right font-semibold text-fg">{value}</dd>
            </div>
          ))}
        </dl>
        <Alert>{error}</Alert>
        <div className="flex justify-end gap-2">
          <Button ref={cancelRef} type="button" variant="secondary" disabled={pending} onClick={() => dismiss()}>
            Cancelar
          </Button>
          <Button type="button" variant={confirmVariant} loading={pending} onClick={() => void confirm()}>
            {pending ? 'Enviando…' : error ? 'Tentar de novo' : confirmLabel}
          </Button>
        </div>
      </div>
    </Modal>
  )
}
