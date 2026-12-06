/**
 * Theme is deliberately browser-local, matching Laravel's Flux appearance
 * preference: it follows this browser, not the account, so a new device starts
 * on Light until the person chooses again.
 */
export type Theme = 'light' | 'dark' | 'system'

const STORAGE_KEY = 'lineledger.theme'

export function storedTheme(storage: Storage | undefined = globalThis.localStorage): Theme {
  try {
    const value = storage?.getItem(STORAGE_KEY)
    if (value === 'light' || value === 'dark' || value === 'system') return value
  } catch {
    // Private browsing can deny storage; fall through to Light.
  }
  return 'light'
}

export function saveTheme(theme: Theme, storage: Storage | undefined = globalThis.localStorage): void {
  try {
    storage?.setItem(STORAGE_KEY, theme)
  } catch {
    // The class below still applies for this page.
  }
}

export function resolveTheme(theme: Theme, prefersDark: boolean): 'light' | 'dark' {
  if (theme === 'system') return prefersDark ? 'dark' : 'light'
  return theme
}

export function applyTheme(
  theme: Theme,
  root: HTMLElement | undefined = globalThis.document?.documentElement,
  prefersDark = globalThis.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false,
): void {
  if (!root) return
  root.dataset.theme = resolveTheme(theme, prefersDark)
}

export function applyStoredTheme(): void {
  applyTheme(storedTheme())
}

/** Re-apply the effective theme when the operating system changes while
 * "System" is selected. Returns an unsubscribe function. */
export function watchSystemTheme(
  current: () => Theme,
  onChange: (theme: 'light' | 'dark') => void,
): () => void {
  const query = globalThis.matchMedia?.('(prefers-color-scheme: dark)')
  if (!query) return () => undefined
  const listener = (event: MediaQueryListEvent) => {
    if (current() === 'system') onChange(event.matches ? 'dark' : 'light')
  }
  query.addEventListener?.('change', listener)
  return () => query.removeEventListener?.('change', listener)
}
