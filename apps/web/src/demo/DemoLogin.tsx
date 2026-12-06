// One click into the demo as Ana, so nobody has to type anything to look around.
import { ArrowRight } from 'lucide-react'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { Button } from '../components/ui'
import { login } from '../lib/api'
import { DEMO_EMAIL, DEMO_PASSWORD } from './core'

export default function DemoLogin() {
  const nav = useNavigate()
  const [busy, setBusy] = useState(false)
  async function enter() {
    setBusy(true)
    try {
      await login(DEMO_EMAIL, DEMO_PASSWORD)
      nav('/')
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="mb-6 space-y-3 rounded-2xl bg-brand-soft p-4">
      <p className="text-sm text-fg-2">
        Este é um demo com dados fictícios, da cliente <b>Ana Souza</b>. Nada é enviado a servidor.
      </p>
      <Button size="lg" className="w-full" loading={busy} onClick={() => void enter()}>
        Entrar na demonstração <ArrowRight className="size-4" />
      </Button>
      <p className="text-xs text-muted">
        Ou entre com <span className="font-mono">{DEMO_EMAIL}</span> e a senha <span className="font-mono">{DEMO_PASSWORD}</span>.
      </p>
    </div>
  )
}
