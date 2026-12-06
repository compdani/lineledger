import PocketBase from 'pocketbase'
import { type Audience, authStorageKey } from './constants'
import { MemoryStorage, SessionAuthStore } from './session-store'

const REFRESH_PATH = '/auth-refresh'

export interface AudienceClients {
  staff: PocketBase
  customer: PocketBase
  employee: PocketBase
}

/**
 * Same-origin PocketBase clients. Each audience has its own session store.
 * App-user auth-refresh is refused here as well as by the server hook.
 */
export function createAudienceClients(baseURL: string, storage: Storage): AudienceClients {
  return {
    staff: createClient(baseURL, storage, 'staff'),
    customer: createClient(baseURL, storage, 'customer'),
    employee: createClient(baseURL, storage, 'employee'),
  }
}

export function createClient(baseURL: string, storage: Storage, audience: Audience): PocketBase {
  const client = new PocketBase(baseURL, new SessionAuthStore(authStorageKey(audience), storage))
  client.autoCancellation(false)
  client.beforeSend = (url, options) => {
    if (url.includes(REFRESH_PATH)) {
      throw new Error('Juniper Tally does not refresh auth tokens.')
    }
    return { url, options }
  }
  return client
}

export function sameOriginBaseURL(): string {
  if (typeof window !== 'undefined' && window.location?.origin && window.location.origin !== 'null') {
    return window.location.origin
  }
  return 'http://127.0.0.1:8090'
}

export function browserStorage(): Storage {
  if (typeof sessionStorage !== 'undefined') {
    return sessionStorage
  }
  return new MemoryStorage()
}

let clients: AudienceClients | null = null

export function clientFor(audience: Audience): PocketBase {
  if (!clients) {
    clients = createAudienceClients(sameOriginBaseURL(), browserStorage())
  }
  return clients[audience]
}

export function useClients(next: AudienceClients | null): void {
  clients = next
}

export function resetClients(): void {
  clients = null
}
