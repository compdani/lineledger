import type { FailureCode } from '@/auth/types'
import type { MessageKey } from './en'

export function failureMessageKey(code: FailureCode): MessageKey {
  switch (code) {
    case 'mfa_required':
      return 'unexpected'
    case 'mfa_missing':
      return 'mfaMissing'
    case 'invalid_credentials':
      return 'invalidCredentials'
    case 'forbidden':
      return 'forbidden'
    case 'invalid_otp':
      return 'invalidOtp'
    case 'challenge_expired':
      return 'challengeExpired'
    case 'rate_limited':
      return 'rateLimited'
    case 'validation':
      return 'validation'
    case 'missing_token':
      return 'missingToken'
    case 'audience_mismatch':
      return 'audienceMismatch'
    case 'session_invalid':
      return 'sessionInvalid'
    case 'network':
      return 'network'
    case 'passkey_failed':
      return 'passkeyFailed'
    case 'passkey_cancelled':
      return 'passkeyCancelled'
    case 'unexpected':
      return 'unexpected'
  }
}
