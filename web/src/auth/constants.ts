/** PocketBase auth collection names from internal/auth/constants.go. */
export const STAFF_COLLECTION = 'users'
export const CUSTOMER_COLLECTION = 'customer_portal_accounts'
export const EMPLOYEE_COLLECTION = 'employee_portal_accounts'

export const AUDIENCES = ['staff', 'customer', 'employee'] as const
export type Audience = (typeof AUDIENCES)[number]
export type PortalAudience = Exclude<Audience, 'staff'>

/** Staff tokens last 8 hours and portal tokens 1 hour. The JWT exp claim is authoritative. */
export const TOKEN_TTL_SECONDS = {
  staff: 8 * 60 * 60,
  customer: 60 * 60,
  employee: 60 * 60,
} as const

/** OTP and staff MFA challenges expire after five minutes. */
export const CHALLENGE_TTL_MS = 5 * 60 * 1000

/** users and portal OTP length from the identity migration. */
export const OTP_LENGTH = 8

export const COMPANY_SLUG = /^[a-z0-9]+(?:-[a-z0-9]+)*$/

export const ME_PATH = '/api/lineledger/me'

export const AUTH_STORAGE_PREFIX = 'll.auth.'
export const PORTAL_COMPANY_PREFIX = 'll.portal.'

export function authStorageKey(audience: Audience): string {
  return `${AUTH_STORAGE_PREFIX}${audience}`
}

export function portalCompanyKey(audience: PortalAudience): string {
  return `${PORTAL_COMPANY_PREFIX}${audience}.company`
}

export function collectionFor(audience: Audience): string {
  switch (audience) {
    case 'staff':
      return STAFF_COLLECTION
    case 'customer':
      return CUSTOMER_COLLECTION
    case 'employee':
      return EMPLOYEE_COLLECTION
  }
}

export function isAudience(value: string): value is Audience {
  return (AUDIENCES as readonly string[]).includes(value)
}

export function isCompanySlug(value: string): boolean {
  return COMPANY_SLUG.test(value)
}

export function normalizeEmail(email: string): string {
  return email.trim().toLowerCase()
}

/**
 * Mirrors the staff password rule enforced before native reset and signup.
 * The server remains the authority.
 */
export function passwordMeetsPolicy(password: string): boolean {
  const chars = Array.from(password)
  return chars.length >= 12
    && /\p{Ll}/u.test(password)
    && /\p{Lu}/u.test(password)
    && /\p{Nd}/u.test(password)
    && /[\p{P}\p{S}]/u.test(password)
}
