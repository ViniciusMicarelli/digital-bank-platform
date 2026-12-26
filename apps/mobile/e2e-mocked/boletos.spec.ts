import { expect, test, type Page } from '@playwright/test'

const money = (amount: string) => ({ amount, currency: 'BRL' })
const quote = {
  line: '12345678901234567890123456789012345678901234567', formatted_line: '12345.67890 12345.678901 23456.789012 3 45678901234567',
  payee: { name: 'Energia Teste', document: '***.123.***-**', bank: 'Banco Teste' }, due_date: '2026-12-31',
  nominal: money('89.90'), fine: money('0.00'), interest: money('0.00'), total: money('89.90'),
}
const scheduled = { id: 'payment-1', status: 'SCHEDULED', failure_reason: '', payee: quote.payee, due_date: quote.due_date, amount: quote.total, scheduled_for: '2026-12-28', created_at: '2026-12-26T12:00:00Z' }

async function bank(page: Page) {
  const state = {
    payments: [] as (typeof scheduled)[], status: 'SCHEDULED', payFailures: 0, historyFailures: 0, cancelFailures: 0, lookupFailures: 0,
    quote, requests: [] as { method: string; path: string; body: Record<string, string>; key: string | undefined }[],
  }
  await page.clock.setFixedTime(new Date('2026-12-26T12:00:00Z'))
  await page.addInitScript(() => sessionStorage.setItem('db.refresh', 'fixture-refresh'))
  await page.route('**/v1/**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const method = request.method()
    const body = request.postDataJSON() ?? {}
    state.requests.push({ method, path, body, key: request.headers()['idempotency-key'] })
    const json = (data: unknown, status = 200) => route.fulfill({ status, json: data })
    const unavailable = () => json({ error: { code: 'UNAVAILABLE', message: 'Serviço indisponível. Tente novamente.' } }, 503)
    if (path === '/v1/auth/refresh') return json({ access_token: 'fixture-access', refresh_token: 'fixture-refresh' })
    if (path === '/v1/notifications/stream') return route.fulfill({ contentType: 'text/event-stream', body: ': fixture\n\n' })
    if (path === '/v1/me') return json({ customer_id: 'customer-1', role: 'CUSTOMER' })
    if (path === '/v1/me/profile') return json({ name: 'Pessoa Teste', kyc_status: 'APPROVED' })
    if (path === '/v1/accounts') return json({ accounts: [{ id: 'account-1', status: 'ACTIVE' }] })
    if (path === '/v1/boletos/lookup') {
      if (state.lookupFailures-- > 0) return unavailable()
      return json(state.quote)
    }
    if (path === '/v1/accounts/account-1/boleto-payments') {
      if (method === 'GET') {
        if (state.historyFailures-- > 0) return unavailable()
        return json({ payments: state.payments })
      }
      if (state.payFailures-- > 0) return unavailable()
      const payment = { ...scheduled, status: state.status, scheduled_for: body.scheduled_for ?? '2026-12-26', failure_reason: state.status === 'REJECTED' ? 'Saldo insuficiente' : '' }
      state.payments = [payment]
      return json(payment)
    }
    if (path === '/v1/accounts/account-1/boleto-payments/payment-1' && method === 'DELETE') {
      if (state.cancelFailures-- > 0) return unavailable()
      state.payments = [{ ...scheduled, status: 'CANCELLED' }]
      return json(state.payments[0])
    }
    return json({})
  })
  return state
}
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true }).filter({ visible: true }).first()
async function lookup(page: Page) {
  await page.goto('/boletos')
  await page.getByLabel('Linha digitável', { exact: true }).fill(quote.line)
  await button(page, 'Consultar').click()
  await expect(button(page, 'Revisar pagamento')).toBeVisible()
}
const posts = (state: Awaited<ReturnType<typeof bank>>) => state.requests.filter((r) => r.method === 'POST' && r.path.endsWith('/boleto-payments'))

test('reviews a schedule, sends the civil date once, and shows it in history', async ({ page }) => {
  const state = await bank(page)
  await lookup(page)
  await page.getByLabel('Data do pagamento', { exact: true }).fill('28/12/2026')
  await button(page, 'Revisar pagamento').click()
  expect(posts(state)).toHaveLength(0)
  await expect(page.getByText('Data do pagamento: 28/12/2026', { exact: true })).toBeVisible()
  await expect(page.getByText(/O agendamento não reserva saldo/)).toBeVisible()
  await button(page, 'Confirmar agendamento').click()
  await expect(page.getByText('Boleto agendado para 28/12/2026', { exact: true })).toBeVisible()
  expect(posts(state)).toHaveLength(1)
  expect(posts(state)[0].body).toEqual({ line: quote.line, scheduled_for: '2026-12-28' })
  expect(posts(state)[0].key).toMatch(/^[0-9a-f-]{36}$/)
  await expect(page.getByText('Agendado · para 28/12/2026', { exact: true })).toBeVisible()
  await expect(page.getByText('Boleto pago', { exact: true })).toHaveCount(0)
})

test('preserves immediate payment with confirmation and no scheduled_for', async ({ page }) => {
  const state = await bank(page)
  state.status = 'COMPLETED'
  await lookup(page)
  await button(page, 'Revisar pagamento').click()
  expect(posts(state)).toHaveLength(0)
  await button(page, 'Confirmar pagamento').click()
  await expect(page.getByText('Boleto pago', { exact: true })).toBeVisible()
  expect(posts(state)[0].body).toEqual({ line: quote.line })
})

test('invalid, past and after-due dates do not reach the API', async ({ page }) => {
  const state = await bank(page)
  await lookup(page)
  for (const [input, message] of [['31/02/2027', 'Informe uma data válida'], ['25/12/2026', 'não pode estar no passado'], ['01/01/2027', 'Agende até o vencimento']]) {
    await page.getByLabel('Data do pagamento', { exact: true }).fill(input)
    await button(page, 'Revisar pagamento').click()
    await expect(page.getByRole('alert')).toContainText(message)
  }
  expect(posts(state)).toHaveLength(0)
})

test('payment error retains the review and retry key; editing a date rotates it', async ({ page }) => {
  const state = await bank(page)
  state.payFailures = 2
  await lookup(page)
  await page.getByLabel('Data do pagamento', { exact: true }).fill('28/12/2026')
  await button(page, 'Revisar pagamento').click()
  await button(page, 'Confirmar agendamento').click()
  await expect(page.getByRole('alert')).toBeVisible()
  await button(page, 'Confirmar agendamento').click()
  await expect.poll(() => posts(state).length).toBe(2)
  await expect(button(page, 'Voltar e editar')).toBeEnabled()
  expect(posts(state)[0].key).toBe(posts(state)[1].key)
  await button(page, 'Voltar e editar').click()
  await page.getByLabel('Data do pagamento', { exact: true }).fill('29/12/2026')
  await button(page, 'Revisar pagamento').click()
  await button(page, 'Confirmar agendamento').click()
  await expect(page.getByText('Boleto agendado para 29/12/2026', { exact: true })).toBeVisible()
  expect(posts(state)[2].key).not.toBe(posts(state)[0].key)
})

test('cancellation requires confirmation, supports keeping and retrying, refreshes history', async ({ page }) => {
  const state = await bank(page)
  state.payments = [scheduled]
  state.cancelFailures = 1
  await page.goto('/boletos')
  await button(page, 'Cancelar agendamento de Energia Teste').click()
  await button(page, 'Manter agendamento').click()
  expect(state.requests.filter((r) => r.method === 'DELETE')).toHaveLength(0)
  await button(page, 'Cancelar agendamento de Energia Teste').click()
  await button(page, 'Confirmar cancelamento').click()
  await expect(page.getByRole('alert')).toBeVisible()
  await button(page, 'Confirmar cancelamento').click()
  await expect(page.getByText('Cancelado · 26/12/2026', { exact: true })).toBeVisible()
  await expect(button(page, 'Cancelar agendamento de Energia Teste')).toHaveCount(0)
  expect(state.requests.filter((r) => r.method === 'DELETE')).toHaveLength(2)
})

test('history failure is recoverable and never claims an empty list', async ({ page }) => {
  const state = await bank(page)
  state.historyFailures = 3 // Includes the app's automatic query retries.
  state.payments = [scheduled]
  await page.goto('/boletos')
  await expect(button(page, 'Tentar carregar pagamentos')).toBeVisible()
  await expect(page.getByText('Nenhum boleto pago ou agendado ainda.', { exact: true })).toHaveCount(0)
  await button(page, 'Tentar carregar pagamentos').click()
  await expect(button(page, 'Cancelar agendamento de Energia Teste')).toBeVisible()
})

test('a rejected payment reports failure and never says paid', async ({ page }) => {
  const state = await bank(page)
  state.status = 'REJECTED'
  await lookup(page)
  await button(page, 'Revisar pagamento').click()
  await button(page, 'Confirmar pagamento').click()
  await expect(page.getByRole('alert')).toContainText('Boleto não pago: Saldo insuficiente')
  await expect(page.getByText('Boleto pago', { exact: true })).toHaveCount(0)
})

test('changing the boleto invalidates the displayed quote; lookup failure can be retried', async ({ page }) => {
  const state = await bank(page)
  await lookup(page)
  await expect(page.getByLabel('Linha digitável', { exact: true })).toHaveCount(0)
  await button(page, 'Trocar boleto').click()
  state.lookupFailures = 1
  await page.getByLabel('Linha digitável', { exact: true }).fill('another-line')
  await button(page, 'Consultar').click()
  await expect(page.getByRole('alert')).toBeVisible()
  await expect(button(page, 'Revisar pagamento')).toHaveCount(0)
  await button(page, 'Consultar').click()
  await expect(button(page, 'Revisar pagamento')).toBeVisible()
  expect(posts(state)).toHaveLength(0)
})

test('a schedule cannot silently become immediate when the day changes during review', async ({ page }) => {
  const state = await bank(page)
  await lookup(page)
  await page.getByLabel('Data do pagamento', { exact: true }).fill('28/12/2026')
  await button(page, 'Revisar pagamento').click()
  await page.clock.setFixedTime(new Date('2026-12-28T12:00:00Z'))
  await button(page, 'Confirmar agendamento').click()
  await expect(page.getByRole('alert')).toContainText('Revise a data')
  expect(posts(state)).toHaveLength(0)
})
