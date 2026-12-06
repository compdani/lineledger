import { BaseAuthStore, getTokenPayload, isTokenExpired, type AuthRecord } from 'pocketbase'

/**
 * Partitioned sessionStorage auth store.
 * Tokens stay out of localStorage and out of URLs. A token without exp, or
 * with exp in the past, is dropped on load and on save.
 */
export class SessionAuthStore extends BaseAuthStore {
  private readonly storageKey: string
  private readonly storage: Storage

  constructor(storageKey: string, storage: Storage) {
    super()
    this.storageKey = storageKey
    this.storage = storage
    this.hydrate()
  }

  override save(token: string, record?: AuthRecord): void {
    if (!token || !tokenAcceptable(token)) {
      this.clear()
      return
    }
    super.save(token, record)
    this.persist()
  }

  override clear(): void {
    super.clear()
    this.storage.removeItem(this.storageKey)
  }

  /** Drop the session when the JWT exp has passed. Does not call auth-refresh. */
  expireIfNeeded(): boolean {
    if (this.token && !tokenAcceptable(this.token)) {
      this.clear()
      return true
    }
    return false
  }

  private hydrate(): void {
    const raw = this.storage.getItem(this.storageKey)
    if (!raw) {
      return
    }
    try {
      const parsed = JSON.parse(raw) as { token?: unknown; record?: AuthRecord }
      const token = typeof parsed.token === 'string' ? parsed.token : ''
      if (!tokenAcceptable(token)) {
        this.storage.removeItem(this.storageKey)
        return
      }
      super.save(token, parsed.record ?? null)
    } catch {
      this.storage.removeItem(this.storageKey)
    }
  }

  private persist(): void {
    if (!this.token) {
      this.storage.removeItem(this.storageKey)
      return
    }
    this.storage.setItem(this.storageKey, JSON.stringify({
      token: this.token,
      record: this.record,
    }))
  }
}

export function tokenAcceptable(token: string): boolean {
  if (!token || isTokenExpired(token)) {
    return false
  }
  const exp = getTokenPayload(token).exp
  return typeof exp === 'number' && Number.isFinite(exp)
}

export class MemoryStorage implements Storage {
  private readonly items = new Map<string, string>()

  get length(): number {
    return this.items.size
  }

  clear(): void {
    this.items.clear()
  }

  getItem(key: string): string | null {
    return this.items.has(key) ? this.items.get(key)! : null
  }

  key(index: number): string | null {
    return [...this.items.keys()][index] ?? null
  }

  removeItem(key: string): void {
    this.items.delete(key)
  }

  setItem(key: string, value: string): void {
    this.items.set(key, String(value))
  }
}
