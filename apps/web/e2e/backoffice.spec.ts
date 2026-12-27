import { expect, test } from '@playwright/test'
import { ANALYST, confirmMoneyAction, fund, onboard, PASSWORD, randomCPF, REVIEWER, shot, staffLogin } from './helpers'

const api = (path: string) => `http://127.0.0.1:8000${path}`

// Analyst logins share TOTP codes (one use each): staffLogin takes a per-user
// lock so parallel workers take turns, which can add ~30 s per login to the wait.
test.describe.configure({ mode: 'serial', timeout: 300_000 })

test('an analyst approves a manual KYC review from the queue', async ({ page, request }) => {
  // A politically exposed customer (CPF prefix 222) waits for an analyst.
  const tag = crypto.randomUUID().slice(0, 6)
  const name = `Carla ${tag.replace(/[0-9]/g, (d) => 'abcdefghij'[Number(d)])} Dias`
  const email = `pep-${tag}@example.com`
  await request.post(api('/v1/auth/register'), { data: { email, password: PASSWORD, full_name: name } })
  const login = await (await request.post(api('/v1/auth/login'), { data: { email, password: PASSWORD } })).json()
  const auth = { Authorization: `Bearer ${login.access_token}` }
  const cpf = '222' + randomCPF().slice(3)
  const nine = cpf.slice(0, 9).split('').map(Number)
  for (const n of [9, 10]) {
    let sum = 0
    for (let i = 0; i < n; i++) sum += nine[i] * (n + 1 - i)
    nine.push(((sum * 10) % 11) % 10)
  }
  await request.put(api('/v1/me/profile'), { headers: auth, data: { full_name: name, cpf: nine.join(''), birth_date: '1985-03-10',
    address: { postal_code: '01310100', street: 'Av. Paulista', number: '10', city: 'São Paulo', state: 'SP' } } })
  const kyc = await (await request.post(api('/v1/me/kyc'), { headers: auth })).json()
  expect(kyc.kyc_status).toBe('MANUAL_REVIEW')

  await staffLogin(page, ANALYST)
  await page.getByRole('button', { name: new RegExp(name) }).click()
  await expect(page.getByText('Pessoa politicamente exposta').first()).toBeVisible()
  await shot(page, '10-backoffice')
  await page.getByRole('button', { name: 'Aprovar' }).click()
  await expect(page.getByText('Aprovado').first()).toBeVisible()

  const profile = await (await request.get(api('/v1/me/profile'), { headers: auth })).json()
  expect(profile.kyc_status).toBe('APPROVED')
})

test('unblocking an account needs a second analyst', async ({ page, browser, request }) => {
  // A verified customer with an account.
  const email = `bo-${crypto.randomUUID().slice(0, 8)}@example.com`
  const name = 'Davi Rocha'
  await request.post(api('/v1/auth/register'), { data: { email, password: PASSWORD, full_name: name } })
  const login = await (await request.post(api('/v1/auth/login'), { data: { email, password: PASSWORD } })).json()
  const auth = { Authorization: `Bearer ${login.access_token}` }
  await request.put(api('/v1/me/profile'), { headers: auth, data: { full_name: name, cpf: randomCPF(), birth_date: '1990-01-15',
    address: { postal_code: '01310100', street: 'Av. Paulista', number: '20', city: 'São Paulo', state: 'SP' } } })
  expect((await (await request.post(api('/v1/me/kyc'), { headers: auth })).json()).kyc_status).toBe('APPROVED')
  const account = await (await request.post(api('/v1/accounts'), { headers: { ...auth, 'Idempotency-Key': crypto.randomUUID() }, data: {} })).json()
  const me = await (await request.get(api('/v1/me'), { headers: auth })).json()

  // First analyst: blocks the account, then asks to unblock it.
  await staffLogin(page, ANALYST)
  await page.getByLabel('Buscar cliente pelo id').fill(me.customer_id)
  await page.getByRole('button', { name: 'Abrir' }).click()
  await page.getByLabel('Motivo do bloqueio').fill('Suspeita de fraude')
  await page.getByRole('button', { name: 'Bloquear conta' }).click()
  await page.getByLabel('Motivo do desbloqueio').fill('Cliente confirmou as compras')
  await page.getByRole('button', { name: 'Pedir desbloqueio' }).click()
  await expect(page.getByText('Pedido enviado')).toBeVisible()
  await expect(page.getByText('Aguardando outro analista').first()).toBeVisible()
  const status = async () => (await (await request.get(api(`/v1/accounts/${account.id}`), { headers: auth })).json()).status
  expect(await status()).toBe('BLOCKED')

  // Second analyst, in another browser: approves, and the account is active again.
  const other = await browser.newContext()
  const reviewer = await other.newPage()
  await staffLogin(reviewer, REVIEWER)
  const item = reviewer.getByRole('listitem').filter({ hasText: `${name} · conta ${account.number}` })
  await item.getByRole('button', { name: 'Aprovar' }).click()
  await expect.poll(status).toBe('ACTIVE')
  await reviewer.getByLabel('Buscar cliente pelo id').fill(me.customer_id)
  await reviewer.getByRole('button', { name: 'Abrir' }).click()
  await expect(reviewer.getByText('Conta desbloqueada')).toBeVisible()
  await expect(reviewer.getByText(/Cadeia íntegra/)).toBeVisible()
  await shot(reviewer, '11-backoffice-four-eyes')
  await other.close()
})

test('a customer disputes a card purchase and an analyst refunds it', async ({ page, browser }) => {
  await onboard(page)
  await fund(page, '200,00')
  await page.goto('/cartoes')
  await page.getByRole('button', { name: 'Criar cartão virtual' }).click()
  const merchant = `LOJA ${crypto.randomUUID().slice(0, 6).toUpperCase()}`
  await page.getByLabel('Simular compra de').fill('75')
  await page.getByLabel('Loja', { exact: true }).fill(merchant)
  await confirmMoneyAction(page, 'Passar o cartão')
  await expect(page.getByText('Confirme que é você')).toBeVisible()
  await page.getByLabel('Senha').fill(PASSWORD)
  await page.getByRole('button', { name: 'Confirmar' }).click()
  await expect(page.getByText(/Aprovada: R\$ 75,00/)).toBeVisible()

  const row = page.getByRole('listitem').filter({ hasText: merchant })
  await row.getByRole('button', { name: 'Contestar' }).click()
  await page.getByLabel('O que aconteceu?').selectOption('NOT_RECEIVED')
  await page.getByLabel('Conte o que houve (opcional)').fill('O pedido nunca chegou')
  await page.getByRole('button', { name: 'Enviar contestação' }).click()
  await expect(row.getByText('Contestação em análise')).toBeVisible()
  await shot(page, '12-dispute')

  const other = await browser.newContext()
  const staff = await other.newPage()
  await staffLogin(staff, REVIEWER)
  const item = staff.getByRole('listitem').filter({ hasText: merchant })
  await expect(item.getByText('O pedido nunca chegou')).toBeVisible()
  await item.getByRole('button', { name: 'Aceitar e estornar' }).click()
  await expect(item).toHaveCount(0)
  await other.close()

  await page.reload()
  await expect(page.getByRole('listitem').filter({ hasText: merchant }).getByText('Contestação estornada')).toBeVisible()

  // The merchant re-presents the charge and staff take it to arbitration; the customer follows and keeps the money.
  const again = await browser.newContext()
  const staff2 = await again.newPage()
  await staffLogin(staff2, REVIEWER)
  await staff2.getByRole('button', { name: 'Ver aceitas (reapresentação)' }).click()
  const accepted = staff2.getByRole('listitem').filter({ hasText: merchant })
  await accepted.getByLabel(/Motivo/).fill('Entrega comprovada pelo estabelecimento')
  await accepted.getByRole('button', { name: 'Registrar reapresentação' }).click()
  const moving = staff2.getByRole('listitem').filter({ hasText: merchant }).filter({ has: staff2.getByRole('button', { name: 'Levar à arbitragem' }) })
  await moving.getByLabel(/Motivo/).fill('Cliente mantém a contestação')
  await moving.getByRole('button', { name: 'Levar à arbitragem' }).click()
  await expect(staff2.getByRole('listitem').filter({ hasText: merchant }).getByRole('button', { name: /Decidir contra/ })).toBeVisible()
  await again.close()

  await page.reload()
  const mine = page.getByRole('listitem').filter({ hasText: merchant })
  await expect(mine.getByText('Contestação em arbitragem')).toBeVisible()
  await expect(mine.getByText(/O valor estornado continua com você/)).toBeVisible()
})

test('customers cannot open the back office', async ({ page, request }) => {
  const email = `cli-${crypto.randomUUID().slice(0, 8)}@example.com`
  await request.post(api('/v1/auth/register'), { data: { email, password: PASSWORD, full_name: 'Bruno Lima' } })
  await page.goto('/entrar')
  await page.getByLabel('E-mail').fill(email)
  await page.getByLabel('Senha').fill(PASSWORD)
  await page.getByRole('button', { name: 'Entrar' }).click()
  await expect(page.getByRole('heading', { name: 'Vamos abrir sua conta' })).toBeVisible()
  await page.goto('/backoffice')
  await expect(page.getByRole('heading', { name: 'Análises', exact: true })).toHaveCount(0)
})

test('a limit increase goes to an analyst', async ({ page, browser }) => {
  await onboard(page)
  await page.goto('/credito')
  await page.getByRole('button', { name: 'Ativar crédito' }).click()
  await page.getByLabel('Novo limite').fill('5000')
  await page.getByRole('button', { name: 'Pedir novo limite' }).click()
  await expect(page.getByText('Pedido enviado para análise.', { exact: false })).toBeVisible()

  const other = await browser.newContext()
  const staff = await other.newPage()
  await staffLogin(staff, REVIEWER)
  const item = staff.getByRole('listitem').filter({ hasText: 'R$ 1.000,00 → R$ 5.000,00' }).first()
  await item.getByRole('button', { name: 'Aprovar' }).click()
  await item.getByLabel('Limite concedido').fill('3000')
  await item.getByRole('button', { name: 'Confirmar aprovação' }).click()
  await expect(item).toHaveCount(0)
  await other.close()

  await page.reload()
  await expect(page.getByText('R$ 1.000,00 → R$ 5.000,00')).toBeVisible()
  await expect(page.getByText('Limite atual de R$ 3.000,00.', { exact: false })).toBeVisible()
})

test('a limit above R$ 10.000 needs two analysts', async ({ page, browser }) => {
  await onboard(page)
  await page.goto('/credito')
  await page.getByRole('button', { name: 'Ativar crédito' }).click()
  await page.getByLabel('Novo limite').fill('15000')
  await page.getByRole('button', { name: 'Pedir novo limite' }).click()
  await expect(page.getByText('Pedido enviado para análise.', { exact: false })).toBeVisible()

  // The first analyst approves: it goes to a second one.
  const first = await browser.newContext()
  const analyst = await first.newPage()
  await staffLogin(analyst, ANALYST)
  const item = analyst.getByRole('listitem').filter({ hasText: 'R$ 1.000,00 → R$ 15.000,00' }).first()
  await item.getByRole('button', { name: 'Aprovar' }).click()
  await expect(item.getByText('um segundo analista precisa confirmar')).toBeVisible()
  await item.getByLabel('Justificativa para o segundo analista').fill('Renda de R$ 40 mil comprovada')
  await item.getByRole('button', { name: 'Enviar para segundo analista' }).click()
  await expect(item.getByText('aguardando um segundo analista')).toBeVisible()
  await first.close()

  // The second analyst confirms it.
  const second = await browser.newContext()
  const reviewer = await second.newPage()
  await staffLogin(reviewer, REVIEWER)
  const approval = reviewer.getByRole('listitem').filter({ hasText: 'Limite de R$ 15.000,00' }).first()
  await expect(approval.getByText('Renda de R$ 40 mil comprovada')).toBeVisible()
  await shot(reviewer, '20-four-eyes-limit')
  await approval.getByRole('button', { name: 'Aprovar' }).click()
  await expect(approval).toHaveCount(0)
  await second.close()

  await page.reload()
  await expect(page.getByText('Limite atual de R$ 15.000,00.', { exact: false })).toBeVisible()
})

test('a manual credit needs a second analyst', async ({ page, browser, request }) => {
  const email = `bo-${crypto.randomUUID().slice(0, 8)}@example.com`
  const name = 'Elisa Prado'
  await request.post(api('/v1/auth/register'), { data: { email, password: PASSWORD, full_name: name } })
  const login = await (await request.post(api('/v1/auth/login'), { data: { email, password: PASSWORD } })).json()
  const auth = { Authorization: `Bearer ${login.access_token}` }
  await request.put(api('/v1/me/profile'), { headers: auth, data: { full_name: name, cpf: randomCPF(), birth_date: '1991-03-02',
    address: { postal_code: '01310100', street: 'Av. Paulista', number: '30', city: 'São Paulo', state: 'SP' } } })
  expect((await (await request.post(api('/v1/me/kyc'), { headers: auth })).json()).kyc_status).toBe('APPROVED')
  const account = await (await request.post(api('/v1/accounts'), { headers: { ...auth, 'Idempotency-Key': crypto.randomUUID() }, data: {} })).json()
  const me = await (await request.get(api('/v1/me'), { headers: auth })).json()
  const balance = async () => (await (await request.get(api(`/v1/accounts/${account.id}/balance`), { headers: auth })).json()).available.amount

  await staffLogin(page, ANALYST)
  await page.getByLabel('Buscar cliente pelo id').fill(me.customer_id)
  await page.getByRole('button', { name: 'Abrir' }).click()
  await page.getByRole('button', { name: 'Creditar valor na conta' }).click()
  await page.getByLabel('Valor do crédito').fill('25')
  await page.getByLabel('Motivo (o cliente vê)').fill('Estorno da tarifa cobrada por engano.')
  await page.getByRole('button', { name: 'Pedir crédito' }).click()
  await expect(page.getByText('Crédito pedido.')).toBeVisible()
  expect(await balance()).toBe('0.00')

  const other = await browser.newContext()
  const reviewer = await other.newPage()
  await staffLogin(reviewer, REVIEWER)
  const item = reviewer.getByRole('listitem').filter({ hasText: `Crédito de R$ 25,00 para ${name} · conta ${account.number}` })
  await expect(item.getByText('Estorno da tarifa cobrada por engano.', { exact: false })).toBeVisible()
  await shot(reviewer, '22-manual-credit')
  await item.getByRole('button', { name: 'Aprovar' }).click()
  await expect.poll(balance).toBe('25.00')
  await other.close()
})

test('a customer contests a Pix and an analyst accepts it', async ({ page, browser }) => {
  await onboard(page)
  await fund(page, '200,00')
  await page.goto('/pix?aba=enviar')
  await page.getByLabel('Chave Pix').fill('maria@outrobanco.com.br')
  await page.getByRole('button', { name: 'Continuar' }).click()
  await page.getByLabel('Valor').fill('33,37')
  await confirmMoneyAction(page, /^Enviar R\$ 33,37/)
  await expect(page.getByText('Pix enviado').first()).toBeVisible()

  // From the receipt, by keyboard: open, pick the reason, describe, send.
  const story = `Falso vendedor ${crypto.randomUUID().slice(0, 6)}`
  await page.getByRole('button', { name: 'Contestar Pix' }).click()
  const dialog = page.getByRole('dialog', { name: 'Contestar Pix' })
  await expect(dialog.getByLabel('O que aconteceu?')).toBeFocused()
  await dialog.getByLabel('O que aconteceu?').selectOption('SCAM')
  await page.keyboard.press('Tab')
  await expect(dialog.getByLabel('Conte mais (opcional)')).toBeFocused()
  await page.keyboard.type(story)
  await dialog.getByRole('button', { name: 'Contestar Pix' }).click()
  await expect(page.getByText('Pix que você contestou')).toBeVisible()
  await expect(page.getByText('Em análise').first()).toBeVisible()
  await expect(page.getByRole('list', { name: 'Andamento' })).toBeVisible()
  await shot(page, '13-pix-contestation')

  // The same Pix cannot be contested twice: the history shows it.
  await page.goto('/pix?aba=historico')
  await page.getByRole('combobox').selectOption('outgoing')
  await expect(page.getByText('Contestado')).toBeVisible()

  const other = await browser.newContext()
  const staff = await other.newPage()
  await staffLogin(staff, REVIEWER)
  const item = staff.getByRole('listitem').filter({ hasText: story })
  await expect(item.getByText(/R\$ 33,37/).first()).toBeVisible()
  await item.getByRole('button', { name: 'Aceitar e devolver' }).click()
  await item.getByLabel('Motivo da devolução').fill('Golpe confirmado')
  await item.getByRole('button', { name: 'Devolver' }).click()
  await expect(item).toHaveCount(0)
  await other.close()

  await page.goto('/pix?aba=contestacoes')
  await expect(page.getByText('Devolvido').first()).toBeVisible()
  await expect(page.getByText('Motivo da decisão: Golpe confirmado')).toBeVisible()
})

test('arbitration needs a different analyst: whoever accepted, re-presented and escalated cannot decide', async ({ page, browser }) => {
  await onboard(page)
  await fund(page, '200,00')
  await page.goto('/cartoes')
  await page.getByRole('button', { name: 'Criar cartão virtual' }).click()
  const merchant = `LOJA ${crypto.randomUUID().slice(0, 6).toUpperCase()}`
  await page.getByLabel('Simular compra de').fill('60')
  await page.getByLabel('Loja', { exact: true }).fill(merchant)
  await confirmMoneyAction(page, 'Passar o cartão')
  await expect(page.getByText('Confirme que é você')).toBeVisible()
  await page.getByLabel('Senha').fill(PASSWORD)
  await page.getByRole('button', { name: 'Confirmar' }).click()
  await expect(page.getByText(/Aprovada: R\$ 60,00/)).toBeVisible()
  const row = page.getByRole('listitem').filter({ hasText: merchant })
  await row.getByRole('button', { name: 'Contestar' }).click()
  await page.getByLabel('O que aconteceu?').selectOption('NOT_RECEIVED')
  await page.getByLabel('Conte o que houve (opcional)').fill('Produto nunca entregue')
  await page.getByRole('button', { name: 'Enviar contestação' }).click()
  await expect(row.getByText('Contestação em análise')).toBeVisible()

  // One analyst (REVIEWER) accepts, records the representment and escalates; the same one is refused the final decision.
  const first = await browser.newContext()
  const rev = await first.newPage()
  await staffLogin(rev, REVIEWER)
  const open = rev.getByRole('listitem').filter({ hasText: merchant })
  await open.getByRole('button', { name: 'Aceitar e estornar' }).click()
  await rev.getByRole('button', { name: 'Ver aceitas (reapresentação)' }).click()
  const accepted = rev.getByRole('listitem').filter({ hasText: merchant })
  await accepted.getByLabel(/Motivo/).fill('Entrega comprovada pelo estabelecimento')
  await accepted.getByRole('button', { name: 'Registrar reapresentação' }).click()
  const moving = rev.getByRole('listitem').filter({ hasText: merchant }).filter({ has: rev.getByRole('button', { name: 'Levar à arbitragem' }) })
  await moving.getByLabel(/Motivo/).fill('Cliente mantém a contestação')
  await moving.getByRole('button', { name: 'Levar à arbitragem' }).click()
  const arbitration = rev.getByRole('listitem').filter({ hasText: merchant }).filter({ has: rev.getByRole('button', { name: /Decidir contra/ }) })
  await expect(arbitration).toBeVisible()
  await arbitration.getByLabel(/Motivo da decisão final/).fill('Tentativa do mesmo analista')
  await arbitration.getByRole('button', { name: /Decidir contra/ }).click()
  await expect(arbitration.getByRole('alert')).toContainText('precisa de um analista diferente')
  await expect(arbitration.getByRole('button', { name: /Decidir contra/ })).toBeVisible()
  await first.close()

  // A different analyst (ANALYST) makes the final decision.
  const second = await browser.newContext()
  const ana = await second.newPage()
  await staffLogin(ana, ANALYST)
  const final = ana.getByRole('listitem').filter({ hasText: merchant })
  await final.getByLabel(/Motivo da decisão final/).fill('A bandeira deu razão ao estabelecimento')
  await final.getByRole('button', { name: /Decidir contra/ }).click()
  await expect(final).toHaveCount(0)
  await second.close()

  await page.reload()
  const mine = page.getByRole('listitem').filter({ hasText: merchant })
  await expect(mine.getByText('Contestação estorno mantido')).toBeVisible()
})
