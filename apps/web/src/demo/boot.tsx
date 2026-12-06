// Starts the demo: swaps the network for the in-browser server and shows the banner.
// Loaded only by the demo build (see main.tsx).
import { createRoot } from 'react-dom/client'
import { net } from '../lib/api'
import { Banner } from './Banner'
import { createServer, type DemoStorage } from './server'
import { fakeFetch, fakeStream } from './transport'

/** sessionStorage: the demo lives as long as the tab. Private mode may refuse it; then it lives in memory. */
function sessionStore(): DemoStorage | undefined {
  try {
    const s = window.sessionStorage
    s.getItem('db.demo.probe')
    return s
  } catch {
    return undefined
  }
}

// The banner pushes the app down; the app's own sticky bars move with it.
const CSS = `
body { padding-top: var(--demo-h, 0px); }
header.sticky { top: var(--demo-h, 0px) !important; }
aside.sticky { top: calc(var(--demo-h, 0px) + 0.75rem) !important; height: calc(100vh - var(--demo-h, 0px) - 1.5rem) !important; }
`

export function boot() {
  const server = createServer({ storage: sessionStore() })
  net.fetch = fakeFetch(server)
  net.stream = fakeStream(server)

  const style = document.createElement('style')
  style.textContent = CSS
  document.head.append(style)

  const host = document.createElement('div')
  document.body.append(host)
  createRoot(host).render(<Banner onReset={() => { server.reset(); window.location.reload() }} />)
}
