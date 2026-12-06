// The strip that says, on every screen, that this is a demo.
import { useEffect, useRef } from 'react'

export const REPO_URL = 'https://github.com/ViniciusMicarelli/digital-bank-platform'

export function Banner({ onReset }: { onReset: () => void }) {
  const bar = useRef<HTMLDivElement>(null)
  // The app is pushed down by the height of the strip (it can wrap to two lines on a phone).
  useEffect(() => {
    const el = bar.current
    if (!el) return
    const set = () => document.documentElement.style.setProperty('--demo-h', `${el.offsetHeight}px`)
    set()
    const ro = new ResizeObserver(set)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  return (
    <div
      ref={bar}
      role="note"
      data-demo-banner
      className="fixed inset-x-0 top-0 z-[70] flex flex-wrap items-center justify-center gap-x-3 gap-y-0.5 border-b border-line bg-warning-soft px-3 py-1 text-[11px] leading-tight text-warning"
    >
      <span className="font-medium">Demonstração: dados fictícios, nada é enviado a servidor</span>
      <span className="flex items-center gap-3">
        <button type="button" onClick={onReset} className="font-semibold underline underline-offset-2">Reiniciar demo</button>
        <a href={REPO_URL} target="_blank" rel="noreferrer" className="font-semibold underline underline-offset-2">Código no GitHub</a>
      </span>
    </div>
  )
}
