import type PocketBase from 'pocketbase'
import {
  CHALLENGE_TTL_MS,
  collectionFor,
  normalizeEmail,
  portalCompanyKey,
  type PortalAudience,
} from './constants'
import { classifyAuthError } from './errors'
import { fetchMe } from './me'
import type { AuthFailure, AuthResult } from './types'

export interface PortalChallenge {
  email: string
  otpId: string
  expiresAt: number
}

/**
 * Portal sign-in is OTP only on the audience collection. No staff mfaId is sent.
 * Unknown and ineligible emails get the same request response from the server.
 */
export async function requestPortalOtp(
  client: PocketBase,
  audience: PortalAudience,
  email: string,
  now = Date.now(),
): Promise<{ ok: true; challenge: PortalChallenge } | { ok: false; failure: AuthFailure }> {
  const identity = normalizeEmail(email)
  if (!identity) {
    return { ok: false, failure: { code: 'validation', status: 400, message: '' } }
  }
  try {
    const otp = await client.collection(collectionFor(audience)).requestOTP(identity)
    if (!otp.otpId) {
      return { ok: false, failure: { code: 'unexpected', status: 200, message: '' } }
    }
    return {
      ok: true,
      challenge: { email: identity, otpId: otp.otpId, expiresAt: now + CHALLENGE_TTL_MS },
    }
  } catch (err) {
    return { ok: false, failure: classifyAuthError(err) }
  }
}

export async function completePortalSignIn(
  client: PocketBase,
  audience: PortalAudience,
  challenge: PortalChallenge,
  code: string,
  now = Date.now(),
): Promise<AuthResult> {
  if (!challenge.otpId || now >= challenge.expiresAt) {
    client.authStore.clear()
    return { ok: false, failure: { code: 'challenge_expired', status: 400, message: '' }, restart: true }
  }

  const otp = code.replace(/\s+/g, '')
  try {
    await client.collection(collectionFor(audience)).authWithOTP(challenge.otpId, otp)
  } catch (err) {
    const failure = classifyAuthError(err)
    client.authStore.clear()
    return { ok: false, failure, restart: failure.code === 'challenge_expired' || failure.code === 'forbidden' }
  }

  if (!client.authStore.isValid) {
    client.authStore.clear()
    return { ok: false, failure: { code: 'session_invalid', status: 401, message: '' }, restart: true }
  }

  try {
    const me = await fetchMe(client)
    if (me.audience !== audience) {
      client.authStore.clear()
      return { ok: false, failure: { code: 'audience_mismatch', status: 403, message: '' }, restart: true }
    }
    return { ok: true, me }
  } catch (err) {
    const failure = asFailure(err)
    if (failure.code === 'invalid_credentials' || failure.code === 'forbidden' || failure.code === 'audience_mismatch') {
      client.authStore.clear()
    }
    return { ok: false, failure, restart: false }
  }
}

export function readActivePortalCompany(storage: Storage, audience: PortalAudience): string | null {
  const value = storage.getItem(portalCompanyKey(audience))
  return value && value.length > 0 ? value : null
}

export function writeActivePortalCompany(storage: Storage, audience: PortalAudience, slug: string): void {
  storage.setItem(portalCompanyKey(audience), slug)
}

export function clearActivePortalCompany(storage: Storage, audience: PortalAudience): void {
  storage.removeItem(portalCompanyKey(audience))
}

function asFailure(err: unknown): AuthFailure {
  if (err && typeof err === 'object' && 'code' in err && 'status' in err) {
    return err as AuthFailure
  }
  return { code: 'unexpected', status: 0, message: '' }
}
