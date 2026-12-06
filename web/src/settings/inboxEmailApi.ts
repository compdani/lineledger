import { clientFor } from '@/auth/clients'

/**
 * Per-company inbound-email settings.
 *
 * Mirrors internal/web/inbox_email_settings.go:
 *   GET  /api/lineledger/settings/inbox-email
 *   PUT  /api/lineledger/settings/inbox-email/inbound
 *   POST /api/lineledger/settings/inbox-email/rotate
 *   PUT  /api/lineledger/settings/inbox-email/ocr
 */

const SETTINGS_PATH = '/api/lineledger/settings/inbox-email'

export interface InboxEmailCompany {
  id: string
  slug: string
  name: string
}

export interface InboxEmailSettings {
  company: InboxEmailCompany | null
  inbound_enabled: boolean
  forwarding_address: string
  inbound_domain_configured: boolean
  ocr_enabled: boolean
  operator_ocr_available: boolean
}

export interface InboxEmailApi {
  get(): Promise<InboxEmailSettings>
  saveInbound(enabled: boolean): Promise<InboxEmailSettings>
  rotate(): Promise<InboxEmailSettings>
  saveOcr(enabled: boolean): Promise<InboxEmailSettings>
}

export class InboxEmailApiError extends Error {
  status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'InboxEmailApiError'
    this.status = status
  }
}

function staffToken(): string | null {
  try {
    return clientFor('staff').authStore.token || null
  } catch {
    return null
  }
}

async function request(path: string, method: string, body?: unknown): Promise<InboxEmailSettings> {
  const token = staffToken()
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const response = await fetch(path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const payload = response.headers.get('Content-Type')?.includes('application/json')
    ? await response.json().catch(() => null)
    : null
  if (!response.ok) {
    const message =
      payload && typeof payload === 'object' && typeof (payload as { message?: unknown }).message === 'string'
        ? (payload as { message: string }).message
        : response.status === 403
          ? 'Only an owner or admin can manage inbox email.'
          : 'The inbox email request failed.'
    throw new InboxEmailApiError(response.status, message)
  }
  return payload as InboxEmailSettings
}

export const inboxEmailApi: InboxEmailApi = {
  get: () => request(SETTINGS_PATH, 'GET'),
  saveInbound: (enabled) => request(`${SETTINGS_PATH}/inbound`, 'PUT', { enabled }),
  rotate: () => request(`${SETTINGS_PATH}/rotate`, 'POST'),
  saveOcr: (enabled) => request(`${SETTINGS_PATH}/ocr`, 'PUT', { enabled }),
}
