import type PocketBase from 'pocketbase'
import { normalizeEmail, passwordMeetsPolicy, STAFF_COLLECTION } from './constants'
import { classifyAuthError } from './errors'
import type { AuthFailure } from './types'

export type LifecycleResult = { ok: true } | { ok: false; failure: AuthFailure }

/** Native staff verification. Empty tokens never reach the API. */
export async function confirmStaffVerification(client: PocketBase, token: string): Promise<LifecycleResult> {
  return confirm(token, () => client.collection(STAFF_COLLECTION).confirmVerification(token))
}

export async function confirmStaffPasswordReset(
  client: PocketBase,
  token: string,
  password: string,
  passwordConfirm: string,
): Promise<LifecycleResult> {
  if (!passwordMeetsPolicy(password) || password !== passwordConfirm) {
    return { ok: false, failure: { code: 'validation', status: 400, message: '' } }
  }
  return confirm(token, () => client.collection(STAFF_COLLECTION).confirmPasswordReset(token, password, passwordConfirm))
}

export async function confirmStaffEmailChange(
  client: PocketBase,
  token: string,
  password: string,
): Promise<LifecycleResult> {
  if (!password) {
    return { ok: false, failure: { code: 'validation', status: 400, message: '' } }
  }
  return confirm(token, () => client.collection(STAFF_COLLECTION).confirmEmailChange(token, password))
}

export async function requestStaffVerification(client: PocketBase, email: string, token: string): Promise<LifecycleResult> {
  return requestEmail(email, async (identity) => {
    await client.send(`/api/collections/${STAFF_COLLECTION}/request-verification`, {
      method: 'POST',
      body: { email: identity, verification_request_token: token },
    })
    return true
  })
}

export async function requestStaffPasswordReset(
  client: PocketBase,
  email: string,
  turnstileToken = '',
): Promise<LifecycleResult> {
  return requestEmail(email, (identity) =>
    client
      .collection(STAFF_COLLECTION)
      .requestPasswordReset(identity, turnstileToken ? { turnstileToken } : undefined),
  )
}

export async function requestStaffEmailChange(client: PocketBase, email: string): Promise<LifecycleResult> {
  const identity = normalizeEmail(email)
  if (!identity) {
    return { ok: false, failure: { code: 'validation', status: 400, message: '' } }
  }
  try {
    await client.collection(STAFF_COLLECTION).requestEmailChange(identity)
    return { ok: true }
  } catch (err) {
    return { ok: false, failure: classifyAuthError(err) }
  }
}

async function confirm(token: string, run: () => Promise<boolean>): Promise<LifecycleResult> {
  const value = token.trim()
  if (!value) {
    return { ok: false, failure: { code: 'missing_token', status: 400, message: '' } }
  }
  try {
    await run()
    return { ok: true }
  } catch (err) {
    return { ok: false, failure: classifyAuthError(err) }
  }
}

async function requestEmail(email: string, run: (identity: string) => Promise<boolean>): Promise<LifecycleResult> {
  const identity = normalizeEmail(email)
  if (!identity) {
    return { ok: false, failure: { code: 'validation', status: 400, message: '' } }
  }
  try {
    await run(identity)
    return { ok: true }
  } catch (err) {
    return { ok: false, failure: classifyAuthError(err) }
  }
}
