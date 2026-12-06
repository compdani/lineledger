import { clientFor } from '@/auth/clients'

/** Public invitation acceptance API for /invitations/:token/accept. */

const API_PREFIX = '/api/lineledger'

export interface InvitationPreview {
  id: string
  company_id: string
  company_name: string
  company_slug: string
  email: string
  role: string
  sections: string[]
  invited_by_name: string
  expires_at: string
  status: 'pending' | 'expired' | 'accepted' | 'cancelled'
  expired: boolean
  accepted: boolean
  cancelled: boolean
  registration_open: boolean
}

export interface AcceptedInvitation {
  company_id: string
  company_slug: string
  company_name: string
  role: string
  next: string
}

export interface InvitationRegistrationPayload {
  name: string
  email: string
  password: string
  passwordConfirm: string
  terms: boolean
  turnstileToken?: string
}

export class InvitationApiError extends Error {
  readonly status: number
  readonly fields: Record<string, string[]>

  constructor(status: number, message: string, fields: Record<string, string[]> = {}) {
    super(message)
    this.name = 'InvitationApiError'
    this.status = status
    this.fields = fields
  }
}

export interface InvitationApi {
  preview(token: string): Promise<InvitationPreview>
  accept(token: string): Promise<AcceptedInvitation>
  register(token: string, payload: InvitationRegistrationPayload): Promise<{ company_slug: string; next: string }>
}

export interface InvitationApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export function createInvitationApi(options: InvitationApiOptions = {}): InvitationApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    let body = init.body
    if (body !== undefined && body !== null) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new InvitationApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new InvitationApiError(response.status, errorMessage(payload, response.status), fieldErrors(payload))
    }
    return payload as T
  }

  return {
    preview(token) {
      return request<InvitationPreview>(`${API_PREFIX}/invitations/${encodeURIComponent(token)}`)
    },
    accept(token) {
      return request<AcceptedInvitation>(`${API_PREFIX}/invitations/${encodeURIComponent(token)}/accept`, {
        method: 'POST',
      })
    },
    register(token, payload) {
      return request<{ company_slug: string; next: string }>(
        `${API_PREFIX}/invitations/${encodeURIComponent(token)}/register`,
        {
          method: 'POST',
          body: {
            name: payload.name,
            email: payload.email,
            password: payload.password,
            password_confirm: payload.passwordConfirm,
            terms: payload.terms,
            ...(payload.turnstileToken ? { turnstileToken: payload.turnstileToken } : {}),
          } as unknown as BodyInit,
        },
      )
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
  return `Invitation request failed (${status}).`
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

export const invitationApi: InvitationApi = createInvitationApi()
