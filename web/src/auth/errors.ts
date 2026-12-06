import { ClientResponseError } from 'pocketbase'
import type { AuthFailure, FailureCode } from './types'

export function classifyAuthError(err: unknown): AuthFailure {
  if (!(err instanceof ClientResponseError)) {
    return { code: 'network', status: 0, message: '' }
  }

  const status = err.status
  const message = typeof err.message === 'string' ? err.message : ''
  const mfaId = readMfaId(err.response)

  if (status === 401 && mfaId) {
    return { code: 'mfa_required', status, message, mfaId }
  }
  if (status === 401) {
    return { code: 'invalid_credentials', status, message }
  }
  if (status === 403) {
    const verificationRequestToken = err.response?.data?.verification_request_token
    return { code: 'forbidden', status, message,
      ...(typeof verificationRequestToken === 'string' ? { verificationRequestToken } : {}),
    }
  }
  if (status === 429) {
    return { code: 'rate_limited', status, message }
  }
  if (status === 400) {
    if (message.toLowerCase().includes('authenticate')) {
      return { code: 'invalid_credentials', status, message }
    }
    return { code: codeForBadRequest(message), status, message }
  }
  if (status === 0) {
    return { code: 'network', status, message }
  }
  return { code: 'unexpected', status, message }
}

export function isUnauthorized(err: unknown): boolean {
  return err instanceof ClientResponseError && err.status === 401
}

function readMfaId(response: unknown): string {
  if (!response || typeof response !== 'object' || !('mfaId' in response)) {
    return ''
  }
  const value = (response as { mfaId?: unknown }).mfaId
  return typeof value === 'string' ? value.trim() : ''
}

function codeForBadRequest(message: string): FailureCode {
  const text = message.toLowerCase()
  if (text.includes('mfa') || text.includes('fresh sign-in') || text.includes('password-first')) {
    return 'challenge_expired'
  }
  if (text.includes('expired') && text.includes('otp')) {
    return text.includes('mfa') ? 'challenge_expired' : 'invalid_otp'
  }
  if (text.includes('otp')) {
    return 'invalid_otp'
  }
  if (text.includes('password') || text.includes('email') || text.includes('token') || text.includes('character')) {
    return 'validation'
  }
  return 'validation'
}
