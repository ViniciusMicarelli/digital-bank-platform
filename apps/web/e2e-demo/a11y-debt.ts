/**
 * Accessibility debt that is NOT part of the tab wiring: elements the axe checks of this suite leave out, by selector.
 * Each rule is still run on the whole page except for these selectors, so a new violation anywhere else fails.
 * The same list, with the reason and the fix, is in docs/a11y-debt.md: change both together.
 */
export const a11yDebt: Record<string, string[]> = {
  // Text that is lighter than 4.5:1 on its background in the current palette (not the tabs: those are checked on their own).
  'color-contrast': ['.text-muted', '.text-positive', '.text-brand-strong', '.bg-brand-soft', '.capitalize.bg-surface', '[data-layout-main] ~ p'],
  // Content outside a landmark: the demo banner and the "tempo real" line under <main>.
  region: ['[data-demo-banner]', '[data-layout-main] ~ p'],
}
