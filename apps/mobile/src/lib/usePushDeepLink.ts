import * as Notifications from 'expo-notifications'
import { router } from 'expo-router'
import { useEffect, useRef } from 'react'
import { routeForResponse, syncPush } from './push'

/** While signed in: re-registers the phone if allowed, and opens the screen of the notification that was tapped (also when it launched the app). */
export function usePushDeepLink(signedIn: boolean) {
  const handled = useRef<string | null>(null)
  const last = Notifications.useLastNotificationResponse()
  useEffect(() => {
    if (signedIn) syncPush().catch(() => {})
  }, [signedIn])
  useEffect(() => {
    if (!signedIn || !last) return
    const id = last.notification.request.identifier
    if (handled.current === id) return
    handled.current = id
    const route = routeForResponse(last)
    if (route) router.push(route)
  }, [signedIn, last])
}
