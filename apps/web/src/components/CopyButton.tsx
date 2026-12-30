import { Check, Copy } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { cx } from '../lib/format'

/**
 * Icon button that copies a plain value (Pix key, agency, account number) to the clipboard.
 * Announces the result through a polite live region and shows a small "Copiado" toast.
 */
export function CopyButton({ value, label, className }: { value: string; label: string; className?: string }) {
  const [status, setStatus] = useState<'idle' | 'copied' | 'failed'>('idle')
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(() => () => clearTimeout(timer.current), [])

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value)
      setStatus('copied')
    } catch {
      setStatus('failed')
    }
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setStatus('idle'), 2500)
  }

  const message = status === 'copied' ? `${label} copiado` : status === 'failed' ? `Não foi possível copiar ${label}. Copie manualmente.` : ''
  return (
    <span className="relative inline-flex">
      <button type="button" aria-label={`Copiar ${label}`} title={`Copiar ${label}`} onClick={() => void copy()}
        className={cx('grid size-9 place-items-center rounded-full text-fg-2 transition hover:bg-surface-2 hover:text-fg active:scale-90',
          'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-brand', className)}>
        {status === 'copied' ? <Check aria-hidden className="size-4 text-positive" strokeWidth={2.25} /> : <Copy aria-hidden className="size-4" strokeWidth={2} />}
      </button>
      <span role="status" aria-live="polite" className="sr-only">{message}</span>
      {status !== 'idle' && (
        <span aria-hidden className={cx('pointer-events-none absolute -top-8 right-0 z-10 whitespace-nowrap rounded-lg px-2.5 py-1 text-xs font-medium shadow-lift',
          status === 'copied' ? 'bg-ink text-white' : 'bg-danger text-white')}>
          {status === 'copied' ? 'Copiado!' : 'Falhou'}
        </span>
      )}
    </span>
  )
}
