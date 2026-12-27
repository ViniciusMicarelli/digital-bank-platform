import * as Notifications from 'expo-notifications'
import * as SecureStore from 'expo-secure-store'
import { Platform } from 'react-native'
import { api, client } from './client'

export type PushGroup = 'transactions' | 'security' | 'billing'
export type PushPrefs = Record<PushGroup, boolean>

export type EnableResult =
  | { status: 'enabled' }
  | { status: 'denied' }
  | { status: 'unsupported' }
  | { status: 'error'; message: string }

// Only the id the server gave the device is kept (to revoke it later). The push
// token itself is sent to the API and never stored in the app.
const DEVICE_KEY = 'db.push.device'

export const pushSupported = () => Platform.OS === 'ios' || Platform.OS === 'android'

/** Foreground pushes are not shown by the OS: the live SSE banner already covers them. */
export function configurePushHandler() {
  if (!pushSupported()) return
  Notifications.setNotificationHandler({
    handleNotification: async () => ({ shouldShowBanner: false, shouldShowList: false, shouldPlaySound: false, shouldSetBadge: false }),
  })
}

export async function pushPermission(): Promise<'granted' | 'denied' | 'undetermined' | 'unsupported'> {
  if (!pushSupported()) return 'unsupported'
  const { status } = await Notifications.getPermissionsAsync()
  return status
}

async function register(): Promise<EnableResult> {
  try {
    const token = await Notifications.getDevicePushTokenAsync()
    const device = await api<{ id: string }>('POST', '/v1/push/devices', { body: { platform: Platform.OS, token: String(token.data) } })
    await SecureStore.setItemAsync(DEVICE_KEY, device.id, { keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY })
    return { status: 'enabled' }
  } catch (e) {
    return { status: 'error', message: e instanceof Error ? e.message : 'Não foi possível ativar as notificações.' }
  }
}

/** Asks for the permission (if still undetermined) and registers this phone. */
export async function enablePush(): Promise<EnableResult> {
  if (!pushSupported()) return { status: 'unsupported' }
  try {
    let status = await pushPermission()
    if (status === 'undetermined') status = (await Notifications.requestPermissionsAsync()).status
    if (status !== 'granted') return { status: 'denied' }
  } catch (e) {
    return { status: 'error', message: e instanceof Error ? e.message : 'Não foi possível pedir a permissão.' }
  }
  return register()
}

/** On sign-in: when the permission was already given, registers again (tokens rotate; the API is idempotent). Never prompts. */
export async function syncPush(): Promise<void> {
  if ((await pushPermission().catch(() => 'denied')) === 'granted') await register()
}

/** Revokes this phone's registration. Best effort: the server also revokes it when the login ends. */
export async function disablePush(): Promise<void> {
  if (!pushSupported()) return
  const id = await SecureStore.getItemAsync(DEVICE_KEY).catch(() => null)
  if (!id) return
  try {
    await api('DELETE', `/v1/push/devices/${encodeURIComponent(id)}`)
  } catch (e) {
    // Already gone on the server: nothing left to revoke.
    if (!(e instanceof Error && 'status' in e && (e as { status: number }).status === 404)) throw e
  }
  await SecureStore.deleteItemAsync(DEVICE_KEY)
}

/** Signs out: first removes the push registration (it needs the session), then ends the session even if that failed. */
export const SIGN_OUT_PUSH_TIMEOUT_MS = 4000

export async function signOut(): Promise<void> {
  // On a bad network the revoke must not hold "Sair": give up after a few seconds (the server revokes it with the login anyway).
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<void>((resolve) => { timer = setTimeout(resolve, SIGN_OUT_PUSH_TIMEOUT_MS) })
  await Promise.race([disablePush().catch(() => {}), timeout])
  clearTimeout(timer)
  await client.logout()
}

export const fetchPushPrefs = () => api<PushPrefs>('GET', '/v1/push/preferences')
/** Security is always on (the API answers 400 otherwise): it is never sent. */
export const savePushPrefs = (p: Partial<Omit<PushPrefs, 'security'>>) => {
  const { transactions, billing } = p
  return api<PushPrefs>('PUT', '/v1/push/preferences', { body: { transactions, billing } })
}

/** `digitalbank://notifications/<id>` → the screen that shows it. Anything else is ignored. */
export function routeForDeepLink(link: unknown): '/notificacoes' | null {
  return typeof link === 'string' && /^digitalbank:\/\/notifications\/[A-Za-z0-9_-]{1,128}$/.test(link) ? '/notificacoes' : null
}

export function routeForResponse(r: Notifications.NotificationResponse | null | undefined) {
  return routeForDeepLink(r?.notification.request.content.data?.deep_link)
}
