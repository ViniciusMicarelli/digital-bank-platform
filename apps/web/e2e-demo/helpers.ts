import { expect, type Page } from '@playwright/test'

/** Where the demo build is served (playwright.demo.config.ts). */
export const ORIGIN = 'http://127.0.0.1:4174'

/** Signs in with the one-click button and waits for the home screen. */
export async function enter(page: Page) {
  await page.goto('./')
  await page.getByRole('button', { name: /Entrar na demonstração/ }).click()
  await expect(page.getByText('Saldo disponível')).toBeVisible()
}

/** Every request the page makes that leaves the page's own origin, or that looks like a call to a real API. */
export function watchNetwork(page: Page) {
  const bad: string[] = []
  page.on('request', (r) => {
    const u = new URL(r.url())
    if (u.protocol === 'data:' || u.protocol === 'blob:') return
    if (u.origin !== ORIGIN || u.pathname.startsWith('/v1/') || u.pathname.startsWith('/pix/qr/')) bad.push(`${r.method()} ${r.url()}`)
  })
  return bad
}
