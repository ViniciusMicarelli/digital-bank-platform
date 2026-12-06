import { expect, test } from '@playwright/test'
import { enter } from './helpers'

test('on a phone the banner wraps without covering the app or the tab bar', async ({ page }) => {
  await enter(page)
  const banner = page.locator('[data-demo-banner]')
  await expect(banner).toBeVisible()
  const box = (await banner.boundingBox())!
  expect(box.y).toBe(0)
  expect(box.width).toBeLessThanOrEqual(page.viewportSize()!.width)
  // The app starts below the banner, and nothing scrolls sideways.
  const header = (await page.locator('header.sticky').boundingBox())!
  expect(header.y).toBeGreaterThanOrEqual(box.height - 1)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await expect(page.getByRole('link', { name: 'Pix' }).last()).toBeVisible()
})
