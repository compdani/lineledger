import { clientFor } from '@/auth/clients'

/**
 * The generic fields of Laravel's settings/payroll screen.
 *
 * GET/PUT /api/lineledger/companies/{slug}/payroll-settings
 * The page gate is the Settings section. CRA/Revenu Québec identifiers,
 * dental/remittance settings and workers' compensation stay out with the
 * Canadian payroll scope.
 */

const API_PREFIX = '/api/lineledger/companies'

export interface PayrollSettings {
  standard_annual_hours: number
  overtime_weekly_threshold_hours: string
  banked_overtime_liability: boolean
  portal_team_calendar: boolean
  payroll_contact_name: string
  payroll_contact_email: string
  payroll_contact_phone: string
  payroll_work_location: string
  updated: string
}

export interface PayrollSettingsWritePayload {
  standard_annual_hours?: number
  overtime_weekly_threshold_hours?: string
  banked_overtime_liability?: boolean
  portal_team_calendar?: boolean
  payroll_contact_name?: string
  payroll_contact_email?: string
  payroll_contact_phone?: string
  payroll_work_location?: string
}

export class PayrollSettingsError extends Error {
  readonly status: number
  readonly payload: unknown
  readonly fields: Record<string, string[]>

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'PayrollSettingsError'
    this.status = status
    this.payload = payload
    this.fields = fieldsFrom(payload)
  }
}

function fieldsFrom(payload: unknown): Record<string, string[]> {
  const row = payload as { errors?: Record<string, unknown> } | null
  const out: Record<string, string[]> = {}
  const errors = row?.errors
  if (!errors || typeof errors !== 'object') return out
  for (const [field, value] of Object.entries(errors)) {
    if (Array.isArray(value)) {
      out[field] = value.filter((item): item is string => typeof item === 'string')
    }
  }
  return out
}

function messageFrom(payload: unknown, status: number): string {
  const row = payload as { message?: unknown } | null
  return typeof row?.message === 'string' && row.message ? row.message : `request failed (${status})`
}

export interface PayrollSettingsApi {
  get(slug: string): Promise<PayrollSettings>
  save(slug: string, payload: PayrollSettingsWritePayload): Promise<PayrollSettings>
}

export interface PayrollSettingsApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export function createPayrollSettingsApi(options: PayrollSettingsApiOptions = {}): PayrollSettingsApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) return options.token()
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) headers.set('Authorization', `Bearer ${token}`)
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
      throw new PayrollSettingsError(0, 'network')
    }
    const payload = await response.json().catch(() => null)
    if (!response.ok) {
      throw new PayrollSettingsError(response.status, messageFrom(payload, response.status), payload)
    }
    return payload as T
  }

  function base(slug: string): string {
    return `${API_PREFIX}/${encodeURIComponent(slug)}/payroll-settings`
  }

  return {
    get(slug: string): Promise<PayrollSettings> {
      return request<PayrollSettings>(base(slug))
    },
    save(slug: string, payload: PayrollSettingsWritePayload): Promise<PayrollSettings> {
      return request<PayrollSettings>(base(slug), { method: 'PUT', body: payload as unknown as BodyInit })
    },
  }
}

export const payrollSettingsApi = createPayrollSettingsApi()
