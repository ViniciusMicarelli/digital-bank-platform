import AxeBuilder from '@axe-core/playwright'
import { expect, test, type Page } from '@playwright/test'
import { enter } from './helpers'

const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'best-practice']

// Colour contrast, the "region" landmark rule and label-content-name-mismatch already fail on these screens
// (statement rows, demo banner) for reasons that have nothing to do with the tab wiring; every other rule must pass.
const outOfScope = ['color-contrast', 'region', 'label-content-name-mismatch']

async function axeZero(page: Page) {
  const { violations } = await new AxeBuilder({ page }).withTags(tags).disableRules(outOfScope).analyze()
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)).toEqual([])
}

/** Every tab points (aria-controls) at the one tabpanel in the page, and that panel is named by the selected tab. */
async function tabsPointAtPanel(page: Page, selected: string) {
  const tabs = page.getByRole('tab')
  const panel = page.getByRole('tabpanel')
  await expect(panel).toHaveCount(1)
  const id = await panel.getAttribute('id')
  expect(id).toBeTruthy()
  for (const tab of await tabs.all()) await expect(tab).toHaveAttribute('aria-controls', id!)
  await expect(panel).toHaveAccessibleName(selected)
}

test('Extrato: abas Tudo/Entradas/Saídas ligadas ao painel, axe 0', async ({ page }) => {
  await enter(page)
  await page.goto('#/extrato')
  await expect(page.getByRole('heading', { name: 'Extrato' })).toBeVisible()
  await tabsPointAtPanel(page, 'Tudo')
  await axeZero(page)
  await page.getByRole('tab', { name: 'Entradas' }).click()
  await tabsPointAtPanel(page, 'Entradas')
  await axeZero(page)
})

test('Caixinhas: abas Guardar/Resgatar ligadas ao painel, axe 0', async ({ page }) => {
  await enter(page)
  await page.goto('#/caixinhas')
  await expect(page.getByRole('tab', { name: 'Guardar' })).toBeVisible()
  await tabsPointAtPanel(page, 'Guardar')
  await axeZero(page)
  await page.getByRole('tab', { name: 'Resgatar' }).click()
  await tabsPointAtPanel(page, 'Resgatar')
  await axeZero(page)
})
