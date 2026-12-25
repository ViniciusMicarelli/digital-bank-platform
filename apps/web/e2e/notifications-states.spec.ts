import { expect, test } from '@playwright/test'
import { confirmMoneyAction, fund, onboard } from './helpers'

// The list of notifications has four states; the API answers are faked here (the real list is covered by app.spec.ts):
// empty, a 503 with the retry button, and the recovery after the retry. Only the list call is faked, never money.
test('notifications: empty list, 503 with retry, then the list', async ({ page }) => {
  await onboard(page)
  const list = '**/v1/notifications?limit=50'

  await page.route(list, (route) => route.fulfill({ status: 200, json: { notifications: [], unread_count: 0 } }))
  await page.goto('/notificacoes')
  await expect(page.getByText('Nenhuma notificação ainda.')).toBeVisible()
  await expect(page.getByRole('tab')).toHaveCount(0)

  await page.unroute(list)
  await page.route(list, (route) => route.fulfill({ status: 503, json: { code: 'UNAVAILABLE', message: 'indisponível' } }))
  await page.goto('/notificacoes')
  await expect(page.getByRole('alert').filter({ hasText: 'Não foi possível carregar as notificações.' })).toBeVisible()
  const retry = page.getByRole('button', { name: 'Tentar de novo' })
  await expect(retry).toBeVisible()
  await expect(page.getByText('Nenhuma notificação ainda.')).toHaveCount(0)

  // The service is back: the same button loads the real list.
  await page.unroute(list)
  await retry.click()
  await expect(page.getByText('Cadastro aprovado')).toBeVisible()
  await expect(page.getByRole('alert').filter({ hasText: 'Não foi possível carregar' })).toHaveCount(0)
})

test('Pix: an invalid ?aba= opens the first tab with one tab stop and a labelled tabpanel', async ({ page }) => {
  await onboard(page)
  await page.goto('/pix?aba=invalida')
  await expect(page.getByRole('tab', { name: 'Enviar', selected: true })).toBeVisible()
  await expect(page).toHaveURL(/aba=enviar/)
  await expect(page.locator('[role="tab"][tabindex="0"]')).toHaveCount(1)
  await expect(page.getByRole('tabpanel')).toHaveAccessibleName('Enviar')
  for (const tab of await page.getByRole('tab').all()) await expect(tab).toHaveAttribute('aria-controls', 'pix-tabpanel')
  await expect(page.locator('#pix-tabpanel')).toBeVisible()
})

// A fresh stream only delivers what arrives after it opens. Here the stream opens late, after the payment's
// notification was saved: the list must still show it (the page looks at the list again when the stream connects).
test('notifications: one saved before the stream opens still shows in the list', async ({ page }) => {
  await onboard(page)
  await fund(page, '300,00')
  await page.goto('/boletos')
  await page.getByLabel('Gerar boleto de').fill('89,90')
  await page.getByRole('button', { name: 'Gerar e consultar' }).click()
  await expect(page.getByText('CIA PAULISTA DE ENERGIA')).toBeVisible()
  await confirmMoneyAction(page, 'Pagar agora')
  await expect(page.getByText('Boleto pago').first()).toBeVisible()

  let releaseStream!: () => void
  const streamGate = new Promise<void>((resolve) => { releaseStream = resolve })
  const initialList = page.waitForResponse((r) => r.url().includes('/v1/notifications?limit=50') && r.status() === 200)
  await page.route('**/v1/notifications/stream*', async (route) => {
    await streamGate
    await route.continue()
  })
  await page.goto('/notificacoes')
  await initialList
  releaseStream()
  await expect(page.getByRole('tab', { name: 'Boleto' })).toBeVisible()
})
