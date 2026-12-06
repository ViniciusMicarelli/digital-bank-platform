// Where the demo asks for a password or a code, it says which ones work.
import { DEMO_CODE, DEMO_PASSWORD } from './core'

export default function DemoHint({ onFill }: { onFill: (password: string, code: string) => void }) {
  return (
    <div data-demo-hint className="rounded-2xl bg-warning-soft px-4 py-3 text-sm text-warning">
      <p>
        Demonstração: a senha é <b className="font-mono">{DEMO_PASSWORD}</b> e o código do autenticador é <b className="font-mono">{DEMO_CODE}</b>.
      </p>
      <button type="button" onClick={() => onFill(DEMO_PASSWORD, DEMO_CODE)} className="mt-1 font-semibold underline underline-offset-2">
        Preencher para mim
      </button>
    </div>
  )
}
