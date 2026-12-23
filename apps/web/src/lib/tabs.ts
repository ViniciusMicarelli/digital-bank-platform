/** Index of the tab a key moves to (WAI-ARIA tabs, wrapping), or null if the key is not a tab key. */
export function nextTabIndex(key: string, current: number, count: number): number | null {
  if (count <= 0) return null
  switch (key) {
    case 'ArrowRight': return (current + 1) % count
    case 'ArrowLeft': return (current - 1 + count) % count
    case 'Home': return 0
    case 'End': return count - 1
    default: return null
  }
}

/** The tab a ?aba= value names: the value if it is one of the tabs, else the first tab (an invalid link never leaves a blank page). */
export function resolveTab<T extends string>(raw: string | null, tabs: readonly T[]): T {
  return tabs.find((t) => t === raw) ?? tabs[0]
}

/** DOM id of a tab button, so a tabpanel can name it with aria-labelledby. */
export const tabButtonId = (panelId: string, tab: string) => `${panelId}-tab-${tab}`
