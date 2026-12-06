import { clientFor } from '@/auth/clients'

const API_PREFIX = '/api/lineledger/companies'

export interface OtherName {
  id: number
  record_id: string
  display_name: string
  notes: string
  active: boolean
  duplicate_name_warning: boolean
  updated: string
  created: string
}

export interface OtherNameSave {
  display_name: string
  notes: string
  active: boolean
  expected_updated?: string
}

export type OtherNameRole = 'is_vendor' | 'is_customer' | 'is_employee'

export class OtherNamesApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'OtherNamesApiError'
    this.status = status
    this.payload = payload
  }
}

export interface OtherNamesApi {
  list(slug: string): Promise<OtherName[]>
  create(slug: string, payload: OtherNameSave): Promise<OtherName>
  update(
    slug: string,
    id: number,
    payload: OtherNameSave,
    lease?: { token?: string; version?: string },
  ): Promise<OtherName>
  convert(
    slug: string,
    id: number,
    role: OtherNameRole,
    lease?: { token?: string; version?: string },
  ): Promise<OtherName>
}

export interface OtherNamesApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export function createOtherNamesApi(options: OtherNamesApiOptions = {}): OtherNamesApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) return options.token()
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    if (init.body !== undefined) headers.set('Content-Type', 'application/json')
    const lease = (init as RequestInit & { lease?: { token?: string; version?: string } }).lease
    if (lease?.token) headers.set('X-Edit-Lock-Token', lease.token)
    if (lease?.version) headers.set('X-Edit-Lock-Version', lease.version)
    const token = staffToken()
    if (token) headers.set('Authorization', `Bearer ${token}`)
    const response = await (options.fetchImpl ?? fetch)(`${baseURL}${path}`, {
      ...init,
      headers,
    })
    const text = await response.text()
    let payload: unknown = null
    if (text) {
      try {
        payload = JSON.parse(text)
      } catch {
        payload = text
      }
    }
    if (!response.ok) {
      const message =
        payload && typeof payload === 'object' && 'message' in payload
          ? String((payload as { message?: unknown }).message)
          : `Request failed (${response.status}).`
      throw new OtherNamesApiError(response.status, message, payload)
    }
    return payload as T
  }

  const path = (slug: string) => `${API_PREFIX}/${encodeURIComponent(slug)}/other-names`

  return {
    async list(slug) {
      const response = await request<{ items: OtherName[] }>(path(slug))
      return response.items ?? []
    },
    create(slug, payload) {
      return request<OtherName>(path(slug), { method: 'POST', body: JSON.stringify(payload) })
    },
    update(slug, id, payload, lease) {
      return request<OtherName>(`${path(slug)}/${id}`, {
        method: 'PUT',
        body: JSON.stringify(payload),
        lease,
      } as RequestInit)
    },
    convert(slug, id, role, lease) {
      return request<OtherName>(`${path(slug)}/${id}/actions/convert`, {
        method: 'POST',
        body: JSON.stringify({ role }),
        lease,
      } as RequestInit)
    },
  }
}

export const otherNamesApi = createOtherNamesApi()
