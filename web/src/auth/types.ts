import type { Audience } from './constants'

export interface CompanyMembership {
  id: string
  slug: string
  name: string
  role: string
  sections?: string[]
  disabled_sections?: string[]
}

export interface LegalDocument {
  key: 'terms' | 'privacy'
  version: string
  url: string
}

/** GET /api/lineledger/me. The access service owns the live endpoint. */
export interface Me {
  id: string
  email: string
  name: string
  locale: string
  audience: Audience
  companies: CompanyMembership[]
  current_company?: string
  site_admin?: boolean
  outstandingLegal?: LegalDocument[]
}

export type FailureCode =
  | 'mfa_required'
  | 'mfa_missing'
  | 'invalid_credentials'
  | 'forbidden'
  | 'invalid_otp'
  | 'challenge_expired'
  | 'rate_limited'
  | 'validation'
  | 'missing_token'
  | 'audience_mismatch'
  | 'session_invalid'
  | 'network'
  | 'passkey_failed'
  | 'passkey_cancelled'
  | 'unexpected'

export interface AuthFailure {
  code: FailureCode
  status: number
  message: string
  mfaId?: string
  verificationRequestToken?: string
}

export interface StaffChallenge {
  email: string
  mfaId: string
  otpId: string
  expiresAt: number
}

export type StaffStartResult =
  | { ok: true; challenge: StaffChallenge }
  | { ok: false; failure: AuthFailure; challenge?: StaffChallenge }

export type AuthSuccess = { ok: true; me: Me }
export type AuthResult = AuthSuccess | { ok: false; failure: AuthFailure; restart: boolean }
