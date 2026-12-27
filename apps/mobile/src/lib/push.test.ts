import * as Notifications from 'expo-notifications'
import * as SecureStore from 'expo-secure-store'
import { ApiError } from '@bank/core'
import { api, client } from './client'
import { savePushPrefs, disablePush, enablePush, routeForDeepLink, signOut, syncPush } from './push'

jest.mock('./client', () => ({ api: jest.fn(), client: { logout: jest.fn() } }))
jest.mock('expo-notifications', () => ({
  getPermissionsAsync: jest.fn(),
  requestPermissionsAsync: jest.fn(),
  getDevicePushTokenAsync: jest.fn(),
  setNotificationHandler: jest.fn(),
}))
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 1,
  setItemAsync: jest.fn(),
  getItemAsync: jest.fn(),
  deleteItemAsync: jest.fn(),
}))
jest.mock('react-native', () => ({ Platform: { OS: 'ios' } }))

const N = Notifications as jest.Mocked<typeof Notifications>
const S = SecureStore as jest.Mocked<typeof SecureStore>
const mockApi = api as jest.MockedFunction<typeof api>
const TOKEN = 'apns-token-0123456789abcdef'

beforeEach(() => {
  jest.resetAllMocks()
  N.getDevicePushTokenAsync.mockResolvedValue({ type: 'ios', data: TOKEN })
})

const perm = (status: string) => ({ status }) as never

describe('enablePush', () => {
  it('registers the token and keeps only the device id', async () => {
    N.getPermissionsAsync.mockResolvedValue(perm('undetermined'))
    N.requestPermissionsAsync.mockResolvedValue(perm('granted'))
    mockApi.mockResolvedValue({ id: 'dev-1' })
    expect(await enablePush()).toEqual({ status: 'enabled' })
    expect(mockApi).toHaveBeenCalledWith('POST', '/v1/push/devices', { body: { platform: 'ios', token: TOKEN } })
    expect(S.setItemAsync).toHaveBeenCalledTimes(1)
    expect(S.setItemAsync.mock.calls[0][1]).toBe('dev-1')
    expect(JSON.stringify(S.setItemAsync.mock.calls)).not.toContain(TOKEN)
  })

  it('does not ask again nor register when the permission was denied', async () => {
    N.getPermissionsAsync.mockResolvedValue(perm('denied'))
    expect(await enablePush()).toEqual({ status: 'denied' })
    expect(N.requestPermissionsAsync).not.toHaveBeenCalled()
    expect(N.getDevicePushTokenAsync).not.toHaveBeenCalled()
    expect(mockApi).not.toHaveBeenCalled()
  })

  it('reports denied when the user refuses the prompt', async () => {
    N.getPermissionsAsync.mockResolvedValue(perm('undetermined'))
    N.requestPermissionsAsync.mockResolvedValue(perm('denied'))
    expect(await enablePush()).toEqual({ status: 'denied' })
    expect(mockApi).not.toHaveBeenCalled()
  })

  it('reports an API registration error and stores nothing', async () => {
    N.getPermissionsAsync.mockResolvedValue(perm('granted'))
    mockApi.mockRejectedValue(new ApiError(422, 'TOO_MANY_DEVICES', 'Muitos dispositivos'))
    expect(await enablePush()).toEqual({ status: 'error', message: 'Muitos dispositivos' })
    expect(S.setItemAsync).not.toHaveBeenCalled()
  })

  it('reports an error when the OS gives no token', async () => {
    N.getPermissionsAsync.mockResolvedValue(perm('granted'))
    N.getDevicePushTokenAsync.mockRejectedValue(new Error('no token'))
    expect(await enablePush()).toEqual({ status: 'error', message: 'no token' })
    expect(mockApi).not.toHaveBeenCalled()
  })
})

describe('syncPush', () => {
  it('never prompts: skips when the permission is not granted', async () => {
    N.getPermissionsAsync.mockResolvedValue(perm('undetermined'))
    await syncPush()
    expect(N.requestPermissionsAsync).not.toHaveBeenCalled()
    expect(mockApi).not.toHaveBeenCalled()
  })

  it('registers again when already granted', async () => {
    N.getPermissionsAsync.mockResolvedValue(perm('granted'))
    mockApi.mockResolvedValue({ id: 'dev-1' })
    await syncPush()
    expect(mockApi).toHaveBeenCalledWith('POST', '/v1/push/devices', expect.anything())
  })
})

describe('disablePush / signOut', () => {
  it('revokes the stored device and forgets it', async () => {
    S.getItemAsync.mockResolvedValue('dev-1')
    await disablePush()
    expect(mockApi).toHaveBeenCalledWith('DELETE', '/v1/push/devices/dev-1')
    expect(S.deleteItemAsync).toHaveBeenCalled()
  })

  it('does nothing when no device was registered', async () => {
    S.getItemAsync.mockResolvedValue(null)
    await disablePush()
    expect(mockApi).not.toHaveBeenCalled()
  })

  it('treats 404 as already revoked', async () => {
    S.getItemAsync.mockResolvedValue('dev-1')
    mockApi.mockRejectedValue(new ApiError(404, 'NOT_FOUND', 'x'))
    await disablePush()
    expect(S.deleteItemAsync).toHaveBeenCalled()
  })

  it('revokes before logging out', async () => {
    const order: string[] = []
    S.getItemAsync.mockResolvedValue('dev-1')
    mockApi.mockImplementation(async () => { order.push('delete') })
    ;(client.logout as jest.Mock).mockImplementation(async () => { order.push('logout') })
    await signOut()
    expect(order).toEqual(['delete', 'logout'])
  })

  it('does not wait more than 4 s for a revoke that hangs', async () => {
    jest.useFakeTimers()
    try {
      S.getItemAsync.mockResolvedValue('dev-1')
      mockApi.mockReturnValue(new Promise(() => {}))
      const done = signOut()
      await jest.advanceTimersByTimeAsync(4000)
      await done
      expect(client.logout).toHaveBeenCalled()
    } finally {
      jest.useRealTimers()
    }
  })

  it('still logs out when the revoke fails', async () => {
    S.getItemAsync.mockResolvedValue('dev-1')
    mockApi.mockRejectedValue(new Error('offline'))
    await signOut()
    expect(client.logout).toHaveBeenCalled()
  })
})

describe('savePushPrefs', () => {
  it('never sends security, even if a caller passes it', async () => {
    mockApi.mockResolvedValue({})
    await savePushPrefs({ billing: false, security: false } as never)
    expect(mockApi).toHaveBeenCalledWith('PUT', '/v1/push/preferences', { body: { transactions: undefined, billing: false } })
    expect(JSON.stringify(mockApi.mock.calls[0][2])).not.toContain('security')
  })
})

describe('routeForDeepLink', () => {
  it('opens the notifications screen for the push deep link', () => {
    expect(routeForDeepLink('digitalbank://notifications/3f2a-91')).toBe('/notificacoes')
  })
  it.each([undefined, 42, 'https://evil.example/notifications/1', 'digitalbank://pix/1', 'digitalbank://notifications/', 'digitalbank://notifications/a/b'])('ignores %p', (l) => {
    expect(routeForDeepLink(l)).toBeNull()
  })
})
