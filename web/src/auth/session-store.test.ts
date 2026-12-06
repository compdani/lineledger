import { describe, expect, it } from 'vitest'
import { authStorageKey } from './constants'
import { MemoryStorage, SessionAuthStore } from './session-store'
import { authRecord, tokenWithExp, tokenWithoutExp } from './testing'

describe('SessionAuthStore', () => {
  it('keeps each audience in its own sessionStorage key and ignores localStorage', () => {
    const session = new MemoryStorage()
    const local = new MemoryStorage()
    Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: local })

    const staff = new SessionAuthStore(authStorageKey('staff'), session)
    const customer = new SessionAuthStore(authStorageKey('customer'), session)
    staff.save(tokenWithExp(60), authRecord())

    expect(staff.token).not.toBe('')
    expect(staff.isValid).toBe(true)
    expect(customer.token).toBe('')
    expect(session.getItem(authStorageKey('staff'))).toContain(staff.token)
    expect(session.getItem(authStorageKey('customer'))).toBeNull()
    expect(local.length).toBe(0)

    const reloaded = new SessionAuthStore(authStorageKey('staff'), session)
    expect(reloaded.token).toBe(staff.token)
    expect(local.length).toBe(0)
  })

  it('drops expired tokens and tokens without exp instead of refreshing them', () => {
    const storage = new MemoryStorage()
    storage.setItem(authStorageKey('employee'), JSON.stringify({
      token: tokenWithExp(-10),
      record: authRecord('employee_portal_accounts'),
    }))
    const expired = new SessionAuthStore(authStorageKey('employee'), storage)
    expect(expired.token).toBe('')
    expect(storage.getItem(authStorageKey('employee'))).toBeNull()

    const fresh = new SessionAuthStore(authStorageKey('staff'), new MemoryStorage())
    fresh.save(tokenWithoutExp(), authRecord())
    expect(fresh.token).toBe('')
  })

  it('clears the partition on sign-out', () => {
    const storage = new MemoryStorage()
    const store = new SessionAuthStore(authStorageKey('staff'), storage)
    store.save(tokenWithExp(60), authRecord())
    store.clear()
    expect(store.token).toBe('')
    expect(storage.getItem(authStorageKey('staff'))).toBeNull()
  })
})
