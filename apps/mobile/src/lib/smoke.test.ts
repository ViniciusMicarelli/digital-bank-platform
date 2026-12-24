import { apiURL } from './client'

test('client module loads under jest-expo', () => {
  expect(typeof apiURL()).toBe('string')
})
