import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import App from './App'
import { SessionProvider } from './app/session'
import { ThemeProvider } from './app/theme'
import { ApiError } from './lib/api'
import './index.css'

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      // Business errors (4xx) are answers, not outages: do not retry them.
      retry: (count, err) => !(err instanceof ApiError && err.status < 500) && count < 2,
    },
  },
})

// The demo build runs the bank in the browser. Elsewhere VITE_DEMO is undefined at build time,
// so this branch and the demo chunk are gone from the bundle.
if (import.meta.env.VITE_DEMO) (await import('./demo/boot')).boot()

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ThemeProvider>
    <SessionProvider>
      <QueryClientProvider client={queryClient}>
        <App />
      </QueryClientProvider>
    </SessionProvider>
    </ThemeProvider>
  </StrictMode>,
)
