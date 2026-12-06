export interface PublicConfig {
  turnstile: {
    enabled: boolean
    site_key: string
  }
}

const DISABLED: PublicConfig = { turnstile: { enabled: false, site_key: '' } }

let cached: Promise<PublicConfig> | null = null

/**
 * Fetch the browser-safe public configuration once. Any failure (offline,
 * older server, tests without a stub) is treated as "no optional integration",
 * which is exactly how an unconfigured install behaves.
 */
export function loadPublicConfig(fetchImpl: typeof fetch = globalThis.fetch.bind(globalThis)): Promise<PublicConfig> {
  if (!cached) {
    cached = fetchImpl('/api/lineledger/public-config', {
      method: 'GET',
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
    })
      .then(async (response) => {
        if (!response.ok) {
          return DISABLED
        }
        const body = (await response.json()) as Partial<PublicConfig> | null
        const turnstile = body?.turnstile
        if (!turnstile || turnstile.enabled !== true || typeof turnstile.site_key !== 'string') {
          return DISABLED
        }
        return { turnstile: { enabled: true, site_key: turnstile.site_key } }
      })
      .catch(() => DISABLED)
  }
  return cached
}

/** Test helper: forget the cached config between cases. */
export function resetPublicConfigCache(): void {
  cached = null
}
