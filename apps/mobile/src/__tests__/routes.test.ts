import { readdirSync } from 'node:fs'
import { join } from 'node:path'

function testFiles(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap(entry => {
    const path = join(directory, entry.name)
    if (entry.isDirectory()) return testFiles(path)
    return /\.(test|spec)\.[cm]?[jt]sx?$/.test(entry.name) ? [path] : []
  })
}

it('keeps test files outside the Expo Router route directory', () => {
  expect(testFiles(join(__dirname, '../app'))).toEqual([])
})
