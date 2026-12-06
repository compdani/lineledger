import { clientFor } from '@/auth/clients'
import { CompanyApiError, type SaveLease } from './api'

/**
 * Owner company-administration API: members, invitations and branding.
 *
 * GET/PUT/DELETE /api/lineledger/companies/{slug}/members...
 * GET/POST/DELETE /api/lineledger/companies/{slug}/invitations...
 * GET/PUT      /api/lineledger/companies/{slug}/branding
 * POST/DELETE  /api/lineledger/companies/{slug}/branding/logo/{kind}
 */

const API_PREFIX = '/api/lineledger'

export type CompanyRole = 'owner' | 'admin' | 'accountant' | 'custom'
export type CompanySection =
  | 'customers'
  | 'vendors'
  | 'employees'
  | 'payroll'
  | 'inventory'
  | 'accounting'
  | 'banking'
  | 'inbox'
  | 'fundraising'
  | 'reports'
  | 'lists'
  | 'documents'
  | 'settings'

export const companyRoles: { value: CompanyRole; label: string }[] = [
  { value: 'admin', label: 'Admin' },
  { value: 'accountant', label: 'Accountant' },
  { value: 'custom', label: 'Custom' },
]

export const companySections: { value: CompanySection; label: string }[] = [
  { value: 'customers', label: 'Customers' },
  { value: 'vendors', label: 'Vendors' },
  { value: 'employees', label: 'Employees' },
  { value: 'payroll', label: 'Payroll' },
  { value: 'inventory', label: 'Inventory' },
  { value: 'accounting', label: 'Accounting' },
  { value: 'banking', label: 'Banking' },
  { value: 'inbox', label: 'Inbox' },
  { value: 'fundraising', label: 'Fundraising' },
  { value: 'reports', label: 'Reports' },
  { value: 'lists', label: 'Lists' },
  { value: 'documents', label: 'Documents' },
  { value: 'settings', label: 'Settings' },
]

export interface CompanyMember {
  user_id: string
  name: string
  email: string
  role: CompanyRole
  sections: CompanySection[]
  custom_sections: CompanySection[]
  is_owner: boolean
  membership_since: string
}

export type InvitationStatus = 'pending' | 'expired' | 'accepted' | 'cancelled'

export interface CompanyInvitation {
  id: string
  email: string
  role: CompanyRole
  sections: CompanySection[]
  invited_by_name: string
  created_at: string
  expires_at: string
  status: InvitationStatus
  expired: boolean
  email_sent: boolean
}

export interface CompanyBranding {
  brand_name: string
  brand_initials: string
  brand_text_color: string
  brand_background_color: string
  document_logo_max_height: number
  logo_url?: string
  document_logo_url?: string
}

export interface CompanyBrandingResult {
  branding: CompanyBranding
  updated: string
}

export interface UpdateMemberPayload {
  role: CompanyRole
  sections?: CompanySection[]
}

export interface CreateInvitationPayload {
  email: string
  role: CompanyRole
  sections?: CompanySection[]
}

export interface UpdateBrandingPayload {
  brand_name?: string
  brand_initials?: string
  brand_text_color?: string
  brand_background_color?: string
  document_logo_max_height?: number
  expected_updated: string
}

export type BrandingLogoKind = 'logo' | 'document_logo'

export interface CompanyAdminApi {
  listMembers(slug: string): Promise<CompanyMember[]>
  updateMember(slug: string, userId: string, payload: UpdateMemberPayload, lease?: SaveLease): Promise<CompanyMember>
  removeMember(slug: string, userId: string, lease?: SaveLease): Promise<void>
  listInvitations(slug: string): Promise<CompanyInvitation[]>
  createInvitation(slug: string, payload: CreateInvitationPayload, lease?: SaveLease): Promise<CompanyInvitation>
  resendInvitation(slug: string, invitationId: string, lease?: SaveLease): Promise<CompanyInvitation>
  revokeInvitation(slug: string, invitationId: string, lease?: SaveLease): Promise<void>
  getBranding(slug: string): Promise<CompanyBrandingResult>
  updateBranding(slug: string, payload: UpdateBrandingPayload, lease?: SaveLease): Promise<CompanyBrandingResult>
  uploadBrandingLogo(
    slug: string,
    kind: BrandingLogoKind,
    file: File,
    lease?: SaveLease,
  ): Promise<CompanyBrandingResult>
  deleteBrandingLogo(slug: string, kind: BrandingLogoKind, lease?: SaveLease): Promise<CompanyBrandingResult>
  fetchBrandingLogo(slug: string, kind: BrandingLogoKind): Promise<Blob>
}

export interface CompanyAdminApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

function adminBase(slug: string): string {
  return `${API_PREFIX}/companies/${encodeURIComponent(slug)}`
}

export function createCompanyAdminApi(options: CompanyAdminApiOptions = {}): CompanyAdminApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  function leaseHeaders(lease?: SaveLease): Headers {
    const headers = new Headers()
    if (lease) {
      headers.set('X-Edit-Lock-Token', lease.token)
      headers.set('X-Edit-Lock-Version', lease.version)
    }
    return headers
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    let body = init.body
    if (body !== undefined && body !== null && !(body instanceof FormData)) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new CompanyApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new CompanyApiError(
        response.status,
        errorMessage(payload, response.status),
        payload,
        fieldErrors(payload),
      )
    }
    return payload as T
  }

  return {
    async listMembers(slug) {
      const payload = await request<{ members?: CompanyMember[] }>(`${adminBase(slug)}/members`)
      return payload.members ?? []
    },
    updateMember(slug, userId, payload, lease) {
      return request<CompanyMember>(`${adminBase(slug)}/members/${encodeURIComponent(userId)}`, {
        method: 'PUT',
        headers: leaseHeaders(lease),
        body: payload as unknown as BodyInit,
      })
    },
    async removeMember(slug, userId, lease) {
      await request<null>(`${adminBase(slug)}/members/${encodeURIComponent(userId)}`, {
        method: 'DELETE',
        headers: leaseHeaders(lease),
      })
    },
    async listInvitations(slug) {
      const payload = await request<{ invitations?: CompanyInvitation[] }>(`${adminBase(slug)}/invitations`)
      return payload.invitations ?? []
    },
    createInvitation(slug, payload, lease) {
      return request<CompanyInvitation>(`${adminBase(slug)}/invitations`, {
        method: 'POST',
        headers: leaseHeaders(lease),
        body: payload as unknown as BodyInit,
      })
    },
    resendInvitation(slug, invitationId, lease) {
      return request<CompanyInvitation>(
        `${adminBase(slug)}/invitations/${encodeURIComponent(invitationId)}/resend`,
        { method: 'POST', headers: leaseHeaders(lease) },
      )
    },
    async revokeInvitation(slug, invitationId, lease) {
      await request<null>(`${adminBase(slug)}/invitations/${encodeURIComponent(invitationId)}`, {
        method: 'DELETE',
        headers: leaseHeaders(lease),
      })
    },
    getBranding(slug) {
      return request<CompanyBrandingResult>(`${adminBase(slug)}/branding`)
    },
    updateBranding(slug, payload, lease) {
      return request<CompanyBrandingResult>(`${adminBase(slug)}/branding`, {
        method: 'PUT',
        headers: leaseHeaders(lease),
        body: payload as unknown as BodyInit,
      })
    },
    uploadBrandingLogo(slug, kind, file, lease) {
      const form = new FormData()
      form.append('file', file)
      return request<CompanyBrandingResult>(`${adminBase(slug)}/branding/logo/${kind}`, {
        method: 'POST',
        headers: leaseHeaders(lease),
        body: form,
      })
    },
    deleteBrandingLogo(slug, kind, lease) {
      return request<CompanyBrandingResult>(`${adminBase(slug)}/branding/logo/${kind}`, {
        method: 'DELETE',
        headers: leaseHeaders(lease),
      })
    },
    async fetchBrandingLogo(slug, kind) {
      const headers = new Headers()
      const token = staffToken()
      if (token) {
        headers.set('Authorization', `Bearer ${token}`)
      }
      const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
      const response = await fetchImpl(`${baseURL}${adminBase(slug)}/branding/logo/${kind}`, { headers })
      if (!response.ok) {
        throw new CompanyApiError(response.status, errorMessage(null, response.status))
      }
      return response.blob()
    },
  }
}

async function readPayload(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text) {
    return null
  }
  try {
    return JSON.parse(text) as unknown
  } catch {
    return text
  }
}

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) {
      return message
    }
  }
  return `Company administration request failed (${status}).`
}

function fieldErrors(payload: unknown): Record<string, string[]> {
  if (!payload || typeof payload !== 'object' || !('errors' in payload)) {
    return {}
  }
  const raw = (payload as { errors?: unknown }).errors
  if (!raw || typeof raw !== 'object') {
    return {}
  }
  const fields: Record<string, string[]> = {}
  for (const [key, value] of Object.entries(raw)) {
    if (Array.isArray(value)) {
      fields[key] = value.filter((item): item is string => typeof item === 'string')
    } else if (typeof value === 'string') {
      fields[key] = [value]
    }
  }
  return fields
}

export const companyAdminApi: CompanyAdminApi = createCompanyAdminApi()
