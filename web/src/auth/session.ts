import type PocketBase from 'pocketbase'
import { browserStorage, clientFor } from './clients'
import { type Audience, isAudience } from './constants'
import { classifyAuthError } from './errors'
import { fetchMe } from './me'
import { clearActivePortalCompany } from './portal'
import { tokenAcceptable } from './session-store'
import type { AuthFailure, Me } from './types'

const cache = new Map<Audience, Me>()

export function cachedMe(audience: Audience): Me | undefined {
  return cache.get(audience)
}

export function rememberMe(me: Me): void {
  if (isAudience(me.audience)) {
    cache.set(me.audience, me)
  }
}

export function clearRememberedMe(audience?: Audience): void {
  if (audience) {
    cache.delete(audience)
    return
  }
  cache.clear()
}

/**
 * Reload validation. Uses the stored token against GET /api/lineledger/me
 * and never calls auth-refresh. Expired tokens are cleared locally first.
 */
export async function validateSession(audience: Audience): Promise<Me> {
  const client = clientFor(audience)
  if (!tokenAcceptable(client.authStore.token)) {
    client.authStore.clear()
    cache.delete(audience)
    const failure: AuthFailure = { code: 'session_invalid', status: 401, message: '' }
    throw failure
  }

  try {
    const me = await fetchMe(client)
    if (me.audience !== audience) {
      client.authStore.clear()
      cache.delete(audience)
      const failure: AuthFailure = { code: 'audience_mismatch', status: 403, message: '' }
      throw failure
    }
    cache.set(audience, me)
    return me
  } catch (err) {
    const failure = asFailure(err)
    if (failure.code === 'invalid_credentials' || failure.code === 'forbidden' || failure.code === 'session_invalid' || failure.code === 'audience_mismatch') {
      client.authStore.clear()
      cache.delete(audience)
    }
    throw failure
  }
}

export function signOut(audience: Audience): void {
  clientFor(audience).authStore.clear()
  cache.delete(audience)
  if (audience !== 'staff') {
    clearActivePortalCompany(browserStorage(), audience)
  }
}

export type LogoutOthersResult = { ok: true; token: string } | { ok: false; failure: AuthFailure }

/**
 * Staff "log out other devices". Posts the current password to logout-all and
 * replaces the stored bearer with the token the server returns for this device.
 */
export async function logoutOtherDevices(client: PocketBase, password: string): Promise<LogoutOthersResult> {
  if (!password) {
    return { ok: false, failure: { code: 'validation', status: 400, message: '' } }
  }
  try {
    const body: unknown = await client.send('/api/lineledger/auth/logout-all', {
      method: 'POST',
      body: { password },
    })
    const token = readLogoutToken(body)
    if (!token) {
      return { ok: false, failure: { code: 'unexpected', status: 200, message: '' } }
    }
    client.authStore.save(token, client.authStore.record)
    return { ok: true, token }
  } catch (err) {
    const failure = classifyAuthError(err)
    if (failure.status === 422) {
      return { ok: false, failure: { code: 'validation', status: 422, message: failure.message } }
    }
    return { ok: false, failure }
  }
}

function readLogoutToken(body: unknown): string {
  if (!body || typeof body !== 'object' || !('token' in body)) {
    return ''
  }
  const token = (body as { token?: unknown }).token
  return typeof token === 'string' ? token.trim() : ''
}

function asFailure(err: unknown): AuthFailure {
  if (err && typeof err === 'object' && 'code' in err && 'status' in err) {
    return err as AuthFailure
  }
  return { code: 'unexpected', status: 0, message: '' }
}
