import { ClientResponseError } from 'pocketbase'
import type PocketBase from 'pocketbase'
import type { AuthFailure } from './types'

/** Public staff registration through PocketBase's native users create route. */

export interface StaffRegistrationPayload {
  name: string
  email: string
  password: string
  passwordConfirm: string
  terms: boolean
  turnstileToken?: string
}

export type StaffRegistrationResult =
  | { ok: true }
  | { ok: false; failure: AuthFailure; fields: Record<string, string> }

export async function registerStaffAccount(
  client: PocketBase,
  payload: StaffRegistrationPayload,
): Promise<StaffRegistrationResult> {
  try {
    await client.send('/api/collections/users/records', {
      method: 'POST',
      body: {
        name: payload.name,
        email: payload.email,
        password: payload.password,
        passwordConfirm: payload.passwordConfirm,
        terms: payload.terms,
        ...(payload.turnstileToken ? { turnstileToken: payload.turnstileToken } : {}),
      },
    })
  } catch (err) {
    return registrationFailure(err)
  }
  return { ok: true }
}

function registrationFailure(err: unknown): StaffRegistrationResult {
  if (!(err instanceof ClientResponseError)) {
    return { ok: false, failure: { code: 'network', status: 0, message: '' }, fields: {} }
  }
  const status = err.status
  const message = typeof err.message === 'string' ? err.message : ''
  const code = status === 403 ? 'forbidden' : status === 429 ? 'rate_limited' : status === 0 ? 'network' : 'validation'
  const fields: Record<string, string> = {}
  const data = err.response?.data
  if (data && typeof data === 'object') {
    for (const [key, value] of Object.entries(data)) {
      if (value && typeof value === 'object' && 'message' in value) {
        const fieldMessage = (value as { message?: unknown }).message
        if (typeof fieldMessage === 'string' && fieldMessage.trim()) {
          fields[key] = fieldMessage
        }
      }
    }
  }
  return { ok: false, failure: { code, status, message }, fields }
}
