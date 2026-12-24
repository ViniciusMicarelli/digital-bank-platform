import AxeBuilder from '@axe-core/playwright'
import { expect, test, type Page } from '@playwright/test'
import { a11yDebt } from './a11y-debt'
import { enter } from './helpers'

const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'best-practice']


const describe = (violations: { id: string; nodes: { target: unknown[] }[] }[]) =>
  violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(' ')).join(', ')}`)

/**
 * Axe 0 on the whole page with every rule on. The rules in a11yDebt run again with only their listed selectors left out
 * (docs/a11y-debt.md); the tabs themselves are held to colour contrast on their own, so they can never hide in the debt list.
 */
async function axeZero(page: Page) {
  const rest = await new AxeBuilder({ page }).withTags(tags).disableRules(Object.keys(a11yDebt)).analyze()
  expect(describe(rest.violations)).toEqual([])
  for (const [rule, selectors] of Object.entries(a11yDebt)) {
    const builder = new AxeBuilder({ page }).withRules([rule])
    for (const selector of selectors) builder.exclude(selector) // one call each: an array would mean a path through iframes
    const result = await builder.analyze()
    expect(describe(result.violations)).toEqual([])
  }
  const tabs = await new AxeBuilder({ page }).include('[role="tablist"]').withRules(['color-contrast']).analyze()
  expect(describe(tabs.violations)).toEqual([])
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
