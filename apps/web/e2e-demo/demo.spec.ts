import { expect, test } from '@playwright/test'
import { enter, watchNetwork } from './helpers'

test('one click in, a banner on every screen, and nothing leaves the browser', async ({ page }) => {
  const bad = watchNetwork(page)
  await page.goto('./')
  await expect(page.getByText('Demonstração: dados fictícios, nada é enviado a servidor')).toBeVisible()
  await expect(page.getByRole('link', { name: 'Código no GitHub' })).toHaveAttribute('href', 'https://github.com/ViniciusMicarelli/digital-bank-platform')
  await page.getByRole('button', { name: /Entrar na demonstração/ }).click()
  await expect(page.getByText('Saldo disponível')).toBeVisible()
  await expect(page.getByText('Demonstração: dados fictícios, nada é enviado a servidor')).toBeVisible()
  // Ana's seeded history is there.
  await expect(page.getByText(/PADARIA SAO JOSE|Empresa X/).first()).toBeVisible()
  for (const path of ['#/extrato', '#/pix', '#/cartoes', '#/credito', '#/boletos', '#/caixinhas', '#/gastos', '#/notificacoes']) {
    await page.goto(path)
    await expect(page.getByText('Demonstração: dados fictícios, nada é enviado a servidor')).toBeVisible()
    await expect(page.getByRole('heading').first()).toBeVisible()
  }
  expect(bad).toEqual([])
})

test('Pix: send to a key, see it in the statement ', async ({ page }) => {
  const bad = watchNetwork(page)
  await enter(page)
  await page.goto('#/pix?aba=enviar')
  await page.getByLabel('Chave Pix').fill('maria@outrobanco.example')
  await page.getByRole('button', { name: 'Continuar' }).click()
  await expect(page.getByText('Maria Oliveira', { exact: true })).toBeVisible()
  await page.getByLabel('Valor').fill('12,34')
  await page.getByRole('button', { name: /^Enviar R\$ 12,34/ }).click()
  await page.getByRole('dialog', { name: 'Confirmar Pix' }).getByRole('button', { name: 'Confirmar', exact: true }).click()
  await expect(page.getByText('Pix enviado').first()).toBeVisible()
  // The live stream (faked in the browser) toasts it.
  await expect(page.getByText('Pix enviado').nth(1)).toBeVisible()

  await page.goto('#/extrato')
  await expect(page.getByText('Maria Oliveira', { exact: true }).first()).toBeVisible()
  await expect(page.getByText(/12,34/).first()).toBeVisible()
  expect(bad).toEqual([])
})

test('statement: filters, search and a receipt', async ({ page }) => {
  await enter(page)
  await page.goto('#/extrato')
  const statement = page.locator('section').last()
  await page.getByRole('tab', { name: 'Saídas' }).click()
  await expect(statement.getByText(/CINEMARK/).first()).toBeVisible()
  await page.getByRole('tab', { name: 'Tudo' }).click()
  await page.getByLabel('Buscar no extrato').fill('cinemark')
  await expect(statement.getByText(/CINEMARK/).first()).toBeVisible()
  await page.getByLabel('Buscar no extrato').fill('ninguém')
  await expect(page.getByText('Nada encontrado com esses filtros.')).toBeVisible()
  await page.getByLabel('Buscar no extrato').fill('cinemark')
  await statement.getByText(/CINEMARK/).first().click()
  await expect(page.getByRole('dialog').getByText('Código de autenticação')).toBeVisible()
  // The receipt's public link works in the hash router.
  await expect(page.getByRole('dialog').getByRole('link', { name: /#\/comprovante\// })).toBeVisible()
})

test('a refresh keeps the session and the changes; Reiniciar demo starts over', async ({ page }) => {
  await enter(page)
  await page.goto('#/pix?aba=chaves')
  await page.getByLabel(/Receber um Pix de outro banco/).fill('250,00')
  await page.getByRole('button', { name: 'Receber', exact: true }).click()
  await expect(page.getByText('Pix recebido').first()).toBeVisible()
  await page.goto('#/extrato')
  await expect(page.getByText(/^Empresa X|Pix recebido/).first()).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Extrato' }).first()).toBeVisible()
  const rows = page.getByText('R$ 250,00')
  await expect(rows.first()).toBeVisible()
  await page.getByRole('button', { name: 'Reiniciar demo' }).click()
  await expect(page.getByRole('heading', { name: 'Extrato' }).first()).toBeVisible()
  await expect(page.getByText('R$ 250,00')).toHaveCount(0)
})

test('a sensitive action asks for the password, and the demo says which', async ({ page }) => {
  await enter(page)
  await page.goto('#/cartoes')
  await page.getByRole('button', { name: /Ver dados|Mostrar|Revelar/ }).first().click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('demo1234')).toBeVisible()
  await dialog.getByRole('button', { name: 'Preencher para mim' }).click()
  await dialog.getByRole('button', { name: 'Confirmar' }).click()
  await expect(page.getByText(/\d{4} \d{4} \d{4} \d{4}/).first()).toBeVisible()
})

test('a direct link works on refresh', async ({ page }) => {
  await enter(page)
  await page.goto('#/caixinhas')
  await page.reload()
  await expect(page.getByRole('heading', { name: /Caixinhas/ }).first()).toBeVisible()
})

test('signup is disabled in the demo and points to the demo sign-in button', async ({ page }) => {
  await page.goto('./')
  await page.getByRole('link', { name: 'Criar conta' }).click()
  await page.getByLabel('Nome completo').fill('Pessoa Exemplo')
  await page.getByLabel('E-mail').fill('pessoa@example.test')
  await page.getByLabel('Senha').fill('senha-ficticia-123')
  await page.getByRole('button', { name: 'Criar conta' }).click()
  await expect(page.getByText('O cadastro está desligado na demonstração. Use o botão "Entrar na demonstração".')).toBeVisible()
})

test('Pix: an invalid ?aba= opens the first tab, with one tab stop and a labelled tabpanel', async ({ page }) => {
  await enter(page)
  await page.goto('#/pix?aba=invalida')
  const first = page.getByRole('tab', { name: 'Enviar' })
  await expect(first).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('tab', { selected: true })).toHaveCount(1)
  await expect(page.locator('[role="tab"][tabindex="0"]')).toHaveCount(1)
  await expect(page).toHaveURL(/aba=enviar/)
  const panel = page.getByRole('tabpanel')
  await expect(panel).toHaveCount(1)
  await expect(panel).toHaveAccessibleName('Enviar')
  const controls = await page.getByRole('tab').evaluateAll((tabs) => tabs.map((t) => t.getAttribute('aria-controls')))
  expect(new Set(controls)).toEqual(new Set(['pix-tabpanel']))
  await expect(page.locator('#pix-tabpanel')).toBeVisible()
  // The keyboard of the tabs still works: arrow right moves to the next tab and keeps the focus on it.
  await first.focus()
  await page.keyboard.press('ArrowRight')
  await expect(page.getByRole('tab', { name: 'Cobrar', selected: true })).toBeFocused()
  await expect(page.getByRole('tabpanel')).toHaveAccessibleName('Cobrar')
})
