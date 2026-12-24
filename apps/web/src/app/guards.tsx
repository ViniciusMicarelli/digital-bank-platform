import { Navigate, Outlet, useLocation } from 'react-router'
import { loginPath, pathAfterLogin } from '../lib/returnTo'
import { LiveNotifications } from './live'
import { useSignedIn } from './contexts'

export function SignedOut() {
  const { search } = useLocation()
  return useSignedIn() ? <Navigate to={pathAfterLogin(search)} replace /> : <Outlet />
}

/** Signed-out visitors (or a session the API rejected with 401) go to the login, which sends them back here afterwards. */
export function SignedIn() {
  const location = useLocation()
  if (!useSignedIn()) return <Navigate to={loginPath(location)} replace />
  return <LiveNotifications><Outlet /></LiveNotifications>
}
