import { clientFor } from '@/auth/clients'

/** Staff actions on a customer contact's payment-portal enrollment. */
const API_PREFIX = '/api/lineledger/companies'

export interface PortalStaffStatus {
  audience: string
  eligible: boolean
  email: string
  display_name: string
  status: 'none' | 'active' | 'reconciliation' | 'revoked' | string
  reconciliation_reason?: string
  payments_enabled: boolean
}

export interface PortalStaffInvitation {
  status: string
  sent: boolean
  email: string
  payments_enabled: boolean
}

export interface PortalEmailPayload {
  to?: string
  cc?: string
  bcc?: string
  message?: string
}

export interface PortalStatementEmailPayload extends PortalEmailPayload {
  start?: string
  end?: string
  type?: 'activity' | 'open'
}

export interface PortalSendResult {
  sent: boolean
}

export interface PortalStaffApi {
  status(slug: string, contactId: number | string): Promise<PortalStaffStatus>
  invite(slug: string, contactId: number | string): Promise<PortalStaffInvitation>
  revoke(slug: string, contactId: number | string): Promise<void>
  sendInvoice(slug: string, invoiceId: number | string, payload?: PortalEmailPayload): Promise<PortalSendResult>
  sendStatement(slug: string, customerId: number | string, payload?: PortalStatementEmailPayload): Promise<PortalSendResult>
}

export interface PortalStaffApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class PortalStaffApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'PortalStaffApiError'
    this.status = status
    this.payload = payload
  }
}

export function createPortalStaffApi(options: PortalStaffApiOptions = {}): PortalStaffApi {
  const baseURL = options.baseUrl ?? ''

  async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers = new Headers()
    headers.set('Accept', 'application/json')
    if (body !== undefined) {
      headers.set('Content-Type', 'application/json')
    }
    const token = options.token ? options.token() : clientFor('staff').authStore.token
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
      })
    } catch {
      throw new PortalStaffApiError(0, 'network')
    }
    const text = await response.text()
    let payload: unknown = null
    if (text) {
      try {
        payload = JSON.parse(text) as unknown
      } catch {
        payload = text
      }
    }
    if (!response.ok) {
      throw new PortalStaffApiError(response.status, message(payload, response.status), payload)
    }
    return (payload ?? {}) as T
  }

  function contactPath(slug: string, contactId: number | string): string {
    return `${API_PREFIX}/${encodeURIComponent(slug)}/contacts/${encodeURIComponent(String(contactId))}/portal`
  }

  return {
    status(slug, contactId) {
      return request<PortalStaffStatus>('GET', contactPath(slug, contactId))
    },
    invite(slug, contactId) {
      return request<PortalStaffInvitation>('POST', `${contactPath(slug, contactId)}/invite`, {})
    },
    revoke(slug, contactId) {
      return request<void>('DELETE', contactPath(slug, contactId))
    },
    sendInvoice(slug, invoiceId, payload = {}) {
      return request<PortalSendResult>(
        'POST',
        `${API_PREFIX}/${encodeURIComponent(slug)}/invoices/${encodeURIComponent(String(invoiceId))}/actions/send-portal`,
        payload,
      )
    },
    sendStatement(slug, customerId, payload = {}) {
      return request<PortalSendResult>(
        'POST',
        `${API_PREFIX}/${encodeURIComponent(slug)}/customers/${encodeURIComponent(String(customerId))}/statement/email`,
        payload,
      )
    },
  }
}

export const portalStaffApi = createPortalStaffApi()

function message(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const text = (payload as { message?: unknown }).message
    if (typeof text === 'string' && text.trim()) {
      return text
    }
  }
  if (typeof payload === 'string' && payload.trim()) {
    return payload
  }
  return `Portal action failed (${status}).`
}
