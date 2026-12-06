import type PocketBase from 'pocketbase'
import { CHALLENGE_TTL_MS, normalizeEmail, STAFF_COLLECTION } from './constants'
import { classifyAuthError } from './errors'
import { fetchMe } from './me'
import type { AuthFailure, AuthResult, StaffChallenge, StaffStartResult } from './types'

/**
 * Staff sign-in is native password, then native email OTP bound to that MFA id.
 * The challenge stays in page memory. A password-only token is discarded.
 */
export async function startStaffSignIn(
  client: PocketBase,
  email: string,
  password: string,
  now = Date.now(),
  turnstileToken = '',
): Promise<StaffStartResult> {
  const identity = normalizeEmail(email)
  if (!identity || !password) {
    return { ok: false, failure: { code: 'validation', status: 400, message: '' } }
  }
  // The SDK merges options.body over its default body, so repeat the two
  // credentials when adding the challenge token.
  const options = turnstileToken ? { body: { identity, password, turnstileToken } } : undefined

  let mfaId = ''
  try {
    await client.collection(STAFF_COLLECTION).authWithPassword(identity, password, options)
    client.authStore.clear()
    return { ok: false, failure: { code: 'mfa_missing', status: 200, message: '' } }
  } catch (err) {
    const failure = classifyAuthError(err)
    if (failure.code !== 'mfa_required' || !failure.mfaId) {
      client.authStore.clear()
      return { ok: false, failure }
    }
    mfaId = failure.mfaId
  }

  const issued = await requestStaffOtp(client, identity, mfaId, now)
  if (!issued.ok) {
    return issued
  }
  return { ok: true, challenge: issued.challenge }
}

export async function resendStaffOtp(
  client: PocketBase,
  challenge: StaffChallenge,
  now = Date.now(),
): Promise<StaffStartResult> {
  if (!challenge.mfaId || now >= challenge.expiresAt) {
    return { ok: false, failure: { code: 'challenge_expired', status: 400, message: '' } }
  }
  return requestStaffOtp(client, challenge.email, challenge.mfaId, challenge.expiresAt - CHALLENGE_TTL_MS)
}

export async function completeStaffSignIn(
  client: PocketBase,
  challenge: StaffChallenge,
  code: string,
  now = Date.now(),
): Promise<AuthResult> {
  if (challengeExpired(challenge, now)) {
    client.authStore.clear()
    return { ok: false, failure: { code: 'challenge_expired', status: 400, message: '' }, restart: true }
  }

  const otp = code.replace(/\s+/g, '')
  try {
    await client.collection(STAFF_COLLECTION).authWithOTP(challenge.otpId, otp, {
      body: {
        otpId: challenge.otpId,
        password: otp,
        mfaId: challenge.mfaId,
      },
    })
  } catch (err) {
    const failure = classifyAuthError(err)
    client.authStore.clear()
    return { ok: false, failure, restart: shouldRestart(failure) }
  }

  if (!client.authStore.isValid) {
    client.authStore.clear()
    return { ok: false, failure: { code: 'session_invalid', status: 401, message: '' }, restart: true }
  }

  try {
    const me = await fetchMe(client)
    if (me.audience !== 'staff') {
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

export function challengeExpired(challenge: StaffChallenge, now = Date.now()): boolean {
  return !challenge.mfaId || !challenge.otpId || now >= challenge.expiresAt
}

async function requestStaffOtp(
  client: PocketBase,
  email: string,
  mfaId: string,
  startedAt: number,
): Promise<StaffStartResult> {
  try {
    const otp = await client.collection(STAFF_COLLECTION).requestOTP(email)
    if (!otp.otpId) {
      return {
        ok: false,
        failure: { code: 'unexpected', status: 200, message: '' },
        challenge: { email, mfaId, otpId: '', expiresAt: startedAt + CHALLENGE_TTL_MS },
      }
    }
    return {
      ok: true,
      challenge: {
        email,
        mfaId,
        otpId: otp.otpId,
        expiresAt: startedAt + CHALLENGE_TTL_MS,
      },
    }
  } catch (err) {
    const failure = classifyAuthError(err)
    return {
      ok: false,
      failure,
      challenge: { email, mfaId, otpId: '', expiresAt: startedAt + CHALLENGE_TTL_MS },
    }
  }
}

function shouldRestart(failure: AuthFailure): boolean {
  return failure.code === 'challenge_expired' || failure.code === 'mfa_missing' || failure.code === 'forbidden'
}

function asFailure(err: unknown): AuthFailure {
  if (err && typeof err === 'object' && 'code' in err && 'status' in err) {
    return err as AuthFailure
  }
  return { code: 'unexpected', status: 0, message: '' }
}
