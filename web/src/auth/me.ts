import type PocketBase from 'pocketbase'
import { ClientResponseError } from 'pocketbase'
import { isAudience, isCompanySlug, ME_PATH, type Audience } from './constants'
import { classifyAuthError } from './errors'
import type { AuthFailure, CompanyMembership, LegalDocument, Me } from './types'

export class MeContractError extends Error {
  readonly failure: AuthFailure = {
    code: 'unexpected',
    status: 0,
    message: 'invalid me contract',
  }

  constructor() {
    super('invalid me contract')
  }
}

export function parseMe(value: unknown): Me {
  const row = asRecord(value)
  const id = requiredString(row.id)
  const email = requiredString(row.email)
  const name = requiredString(row.name)
  const locale = requiredString(row.locale)
  const audience = requiredString(row.audience)
  if (!isAudience(audience) || !Array.isArray(row.companies)) {
    throw new MeContractError()
  }
  return {
    id,
    email,
    name,
    locale,
    audience,
    companies: row.companies.map((company) => parseCompany(company, row.company_access)),
    ...(typeof row.current_company === 'string' && row.current_company ? { current_company: row.current_company } : {}),
    ...(row.site_admin === true ? { site_admin: true } : {}),
    ...(row.outstandingLegal === undefined ? {} : { outstandingLegal: parseLegalDocuments(row.outstandingLegal) }),
  }
}

export async function fetchMe(client: PocketBase): Promise<Me> {
  let payload: unknown
  try {
    payload = await client.send(ME_PATH, { method: 'GET', requestKey: null })
  } catch (err) {
    if (err instanceof ClientResponseError) {
      throw classifyAuthError(err)
    }
    throw classifyAuthError(err)
  }
  try {
    return parseMe(payload)
  } catch (err) {
    if (err instanceof MeContractError) {
      throw err.failure
    }
    throw err
  }
}

export function staffDestination(me: Me): string {
  if (me.audience !== 'staff') {
    return '/login'
  }
  if (me.companies.length === 0) {
    // Laravel's EnsureUserHasCompany middleware sends a user with no company to
    // the welcome setup page, not to an empty picker.
    return '/welcome'
  }
  // Laravel's home redirect opens the user's current company. The port has no
  // personal company fallback, so an unset pointer with several companies
  // still lands on the picker.
  if (me.current_company) {
    const current = me.companies.find((company) => company.slug === me.current_company)
    const path = current ? staffHomePath(current.slug) : null
    if (path) return path
  }
  if (me.companies.length === 1) {
    const path = staffHomePath(me.companies[0]?.slug ?? '')
    if (path) {
      return path
    }
  }
  return '/companies'
}

export function staffHomePath(slug: string): string | null {
  if (!isCompanySlug(slug)) {
    return null
  }
  return `/${slug}/dashboard`
}

export function portalPath(audience: Exclude<Audience, 'staff'>, slug: string, login = false): string | null {
  if (!isCompanySlug(slug)) {
    return null
  }
  const prefix = audience === 'customer' ? '/pay' : '/my-pay'
  return login ? `${prefix}/${slug}/login` : `${prefix}/${slug}`
}

export type PortalDecision = 'enter' | 'switch' | 'denied'

/** A portal session may show a company only after an explicit choice. */
export function portalDecision(me: Me, requestedSlug: string, activeSlug: string | null): PortalDecision {
  const linked = me.companies.some((company) => company.slug === requestedSlug)
  if (!linked || !isCompanySlug(requestedSlug)) {
    return 'denied'
  }
  if (activeSlug && activeSlug !== requestedSlug && me.companies.some((company) => company.slug === activeSlug)) {
    return 'switch'
  }
  return 'enter'
}

export function companyBySlug(me: Me, slug: string): CompanyMembership | undefined {
  return me.companies.find((company) => company.slug === slug)
}

function parseLegalDocuments(value: unknown): LegalDocument[] {
  if (!Array.isArray(value)) {
    throw new MeContractError()
  }
  return value.map((raw) => {
    const document = asRecord(raw)
    const key = document.key
    const version = requiredString(document.version)
    const url = requiredString(document.url)
    if ((key !== 'terms' && key !== 'privacy') || !version || !isLegalDocumentURL(url)) {
      throw new MeContractError()
    }
    return { key, version, url }
  })
}

function parseCompany(value: unknown, companyAccess: unknown): CompanyMembership {
  const row = asRecord(value)
  const slug = requiredString(row.slug)
  if (!isCompanySlug(slug)) {
    throw new MeContractError()
  }
  const access = companyAccess === undefined ? undefined : asRecord(asRecord(companyAccess)[slug])
  return {
    id: requiredString(row.id),
    slug,
    name: requiredString(row.name),
    role: requiredString(row.role),
    ...(Array.isArray(access?.sections) && { sections: access.sections.map(requiredString) }),
    ...(Array.isArray(access?.disabled_sections) && { disabled_sections: access.disabled_sections.map(requiredString) }),
  }
}

// The access service links the fork notices at /terms.html and /privacy.html.
// Absolute https URLs remain valid.
function isLegalDocumentURL(url: string): boolean {
  if (url === '/terms.html' || url === '/privacy.html') {
    return true
  }
  try {
    const parsed = new URL(url)
    return parsed.protocol === 'https:' && parsed.username === '' && parsed.password === ''
  } catch {
    return false
  }
}

function asRecord(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new MeContractError()
  }
  return value as Record<string, unknown>
}

function requiredString(value: unknown): string {
  if (typeof value !== 'string') {
    throw new MeContractError()
  }
  return value
}
