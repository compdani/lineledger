import { ref, type Ref } from 'vue'
import { clientFor } from '@/auth/clients'

/**
 * Read-only module switches used to mirror Laravel's view-level gates. The
 * server keeps every page and API reachable when a switch is off; these flags
 * only hide navigation, list tabs and optional form columns.
 */

const API_PREFIX = '/api/lineledger'

export interface CompanyFeatures {
  features: Record<string, boolean>
}

const cache = new Map<string, Promise<Record<string, boolean>>>()

export function loadCompanyFeatures(slug: string): Promise<Record<string, boolean>> {
  const cached = cache.get(slug)
  if (cached) return cached
  const pending = fetchFeatures(slug).then((value) => {
    cache.set(slug, Promise.resolve(value))
    return value
  })
  cache.set(slug, pending)
  pending.catch(() => cache.delete(slug))
  return pending
}

async function fetchFeatures(slug: string): Promise<Record<string, boolean>> {
  const headers = new Headers({ Accept: 'application/json' })
  const token = clientFor('staff').authStore.token
  if (token) headers.set('Authorization', `Bearer ${token}`)
  const response = await fetch(`${API_PREFIX}/companies/${encodeURIComponent(slug)}/features`, { headers })
  if (!response.ok) throw new Error(`features request failed (${response.status})`)
  const payload = (await response.json()) as CompanyFeatures
  return payload.features ?? {}
}

export function clearCompanyFeaturesCache(): void {
  cache.clear()
}

/**
 * Loads the company's module switches once and defaults unknown keys to true,
 * so an unavailable endpoint never hides a feature that used to be visible.
 */
export function useCompanyFeatures(slug: Ref<string>) {
  const features = ref<Record<string, boolean>>({})
  const loaded = ref(false)

  async function load(): Promise<void> {
    if (!slug.value) return
    try {
      features.value = await loadCompanyFeatures(slug.value)
    } catch {
      features.value = {}
    } finally {
      loaded.value = true
    }
  }

  function enabled(key: string): boolean {
    return features.value[key] ?? true
  }

  return { features, loaded, load, enabled }
}
