import { expect, test } from '@playwright/test'
import { confirmMoneyAction, fund, onboard, shot } from './helpers'

test('mobile layout: bottom navigation', async ({ page }) => {
  await onboard(page)
  const nav = page.locator('nav').last()
  await expect(nav.getByRole('link', { name: /Pix/ })).toBeVisible()
  await nav.getByRole('link', { name: /Extrato/ }).click()
  await expect(page.getByRole('heading', { name: 'Extrato' })).toBeVisible()
  await nav.getByRole('link', { name: /Mais/ }).click()
  await page.getByRole('link', { name: /Boletos/ }).click()
  await expect(page.getByRole('heading', { name: 'Boletos' })).toBeVisible()
  await shot(page, '09-mobile')
})

test('mobile layout: contest a Pix', async ({ page }) => {
  await onboard(page)
  await fund(page, '100,00')
  await page.goto('/pix?aba=enviar')
  await page.getByLabel('Chave Pix').fill('maria@outrobanco.com.br')
  await page.getByRole('button', { name: 'Continuar' }).click()
  await page.getByLabel('Valor').fill('12,34')
  await confirmMoneyAction(page, /^Enviar R\$ 12,34/)
  await expect(page.getByText('Pix enviado').first()).toBeVisible()
  await page.getByRole('button', { name: 'Contestar Pix' }).click()
  const dialog = page.getByRole('dialog', { name: 'Contestar Pix' })
  await dialog.getByLabel('O que aconteceu?').selectOption('ACCOUNT_TAKEOVER')
  await dialog.getByRole('button', { name: 'Contestar Pix' }).click()
  await expect(page.getByText('Pix que você contestou')).toBeVisible()
  await expect(page.getByText('Minha conta foi invadida').first()).toBeVisible()
  await expect(page.getByText('Em análise').first()).toBeVisible()
  await shot(page, '14-mobile-contestation')
})
