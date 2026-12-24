/** Query params after a change: the current ones with `patch` applied; a `null` value removes the key. Never mutates `current`. */
export function mergeParams(current: URLSearchParams | string, patch: Record<string, string | null>): URLSearchParams {
  const next = new URLSearchParams(current)
  for (const [key, value] of Object.entries(patch)) {
    if (value === null) next.delete(key)
    else next.set(key, value)
  }
  return next
}
