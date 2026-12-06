import { test } from '@playwright/test'
import { enter } from './helpers'

// Screenshots for the pull request: SHOTS_DIR=/tmp/shots [COLOR_SCHEME=dark] npm run e2e:demo -- --project shots-desktop
const dir = process.env.SHOTS_DIR
const theme = process.env.COLOR_SCHEME === 'dark' ? 'dark' : 'light'

test.skip(!dir, 'set SHOTS_DIR to take screenshots')

const screens: [string, string][] = [
  ['home', '#/'], ['pix', '#/pix?aba=enviar'], ['pix-keys', '#/pix?aba=chaves'], ['cards', '#/cartoes'], ['statement', '#/extrato'],
  ['credit', '#/credito'], ['boletos', '#/boletos'], ['savings', '#/caixinhas'], ['spending', '#/gastos'], ['notifications', '#/notificacoes'], ['settings', '#/ajustes'],
]

test('screens', async ({ page }, info) => {
  const device = info.project.name.replace('shots-', '')
  await page.goto('./')
  await page.waitForTimeout(1200)
  await page.screenshot({ path: `${dir}/${device}-${theme}-login.png` })
  await enter(page)
  for (const [name, hash] of screens) {
    await page.goto(hash)
    await page.waitForTimeout(1500)
    await page.screenshot({ path: `${dir}/${device}-${theme}-${name}.png`, fullPage: device === 'desktop' })
  }
})
