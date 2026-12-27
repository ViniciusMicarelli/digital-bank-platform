import { expect, test } from '@playwright/test'

test('push preferences: web explains push is for the phone app, and saves one category at a time', async ({ page }) => {
  const prefs = { transactions: true, security: true, billing: true }
  const puts: Record<string, boolean>[] = []
  await page.addInitScript(() => sessionStorage.setItem('db.refresh', 'fixture-refresh'))
  await page.route('**/v1/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const json = (data: unknown, status = 200) => route.fulfill({ status, json: data })
    if (path === '/v1/auth/refresh') return json({ access_token: 'fixture-access', refresh_token: 'fixture-refresh' })
    if (path === '/v1/notifications/stream') return route.fulfill({ contentType: 'text/event-stream', body: ': fixture\n\n' })
    if (path === '/v1/push/preferences') {
      if (request.method() === 'PUT') { const body = request.postDataJSON(); puts.push(body); Object.assign(prefs, body) }
      return json(prefs)
    }
    if (path === '/v1/me') return json({ customer_id: 'customer-1', role: 'CUSTOMER' })
    if (path === '/v1/accounts') return json({ accounts: [{ id: 'account-1', status: 'ACTIVE' }] })
    return json({})
  })
  await page.goto('/notificacoes-push')
  await expect(page.getByText('só funcionam no app do iPhone ou Android').filter({ visible: true }).first()).toBeVisible()
  for (const label of ['Transações', 'Segurança', 'Cobranças']) await expect(page.getByLabel(label, { exact: true }).filter({ visible: true }).first()).toBeVisible()
  await expect(page.getByText('Sempre ativa').filter({ visible: true }).first()).toBeVisible()
  await expect(page.getByLabel('Segurança', { exact: true }).filter({ visible: true }).first()).toBeDisabled()
  await page.getByLabel('Cobranças', { exact: true }).filter({ visible: true }).first().click()
  await expect.poll(() => puts).toEqual([{ billing: false }])
})
