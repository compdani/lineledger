import { clientFor } from '@/auth/clients'
import type { NavigationGroup } from '@/workspace/api'

/**
 * Personal settings: appearance preferences, the per-user sidebar, the legal
 * acceptance history and the step-up-gated security page.
 *
 * GET/PUT /api/lineledger/settings/appearance
 * GET/PUT /api/lineledger/settings/navigation
 * GET     /api/lineledger/settings/legal
 * GET     /api/lineledger/settings/security
 * PUT     /api/lineledger/settings/security/password
 * GET     /api/lineledger/auth/two-factor/status
 * POST    /api/lineledger/auth/two-factor/confirm
 */

const API_PREFIX = '/api/lineledger'

export type CalculatorMode = 'standard' | 'adding_machine'

export interface Appearance {
  calculator_mode: CalculatorMode
  escape_goes_back: boolean
}

export interface AppearanceSave {
  calculator_mode?: CalculatorMode
  escape_goes_back?: boolean
}

export interface LegalDocumentRow {
  key: string
  title: string
  version: string
  url: string
  requires_acceptance: boolean
  accepted_at?: string
  accepted_version?: string
  stale: boolean
}

export interface NavigationCompany {
  id: string
  name: string
  slug: string
}

export interface NavigationSettings {
  company: NavigationCompany | null
  groups: NavigationGroup[]
  hidden: string[]
}

export interface TwoFactorState {
  required: boolean
  confirmed: boolean
  confirmed_at?: string
  expires_at?: string
}

export interface SecurityInfo {
  two_factor: TwoFactorState
  password_policy: string
  email: string
}

export interface StaffSession {
  id: string
  ip: string
  user_agent: string
  last_seen: string
  created: string
  current: boolean
}

export interface ProfileInfo {
  name: string
  email: string
  locale: string
  available_locales: string[]
  email_change_verified: boolean
  verified?: boolean
}

export class SettingsApiError extends Error {
  readonly status: number
  readonly code: string
  readonly fields: Record<string, string[]>

  constructor(status: number, message: string, code = '', fields: Record<string, string[]> = {}) {
    super(message)
    this.name = 'SettingsApiError'
    this.status = status
    this.code = code
    this.fields = fields
  }
}

export interface SettingsApi {
  getAppearance(): Promise<Appearance>
  saveAppearance(input: AppearanceSave): Promise<Appearance>
  getNavigation(): Promise<NavigationSettings>
  saveNavigation(hidden: string[], reset?: boolean, companyId?: string): Promise<NavigationSettings>
  getLegal(): Promise<LegalDocumentRow[]>
  getSecurity(): Promise<SecurityInfo>
  changePassword(currentPassword: string, password: string, confirmation: string): Promise<string>
  listSessions(): Promise<StaffSession[]>
  revokeSession(id: string): Promise<void>
  getProfile(): Promise<ProfileInfo>
  saveProfile(name: string, locale: string): Promise<ProfileInfo>
  deleteProfile(password: string): Promise<void>
  twoFactorStatus(): Promise<TwoFactorState>
  confirmTwoFactor(otpId: string, code: string): Promise<void>
}

export interface SettingsApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export function createSettingsApi(options: SettingsApiOptions = {}): SettingsApi {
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
      throw new SettingsApiError(0, 'network', 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new SettingsApiError(
        response.status,
        errorMessage(payload, response.status),
        errorCode(payload),
        fieldErrors(payload),
      )
    }
    return payload as T
  }

  return {
    getAppearance() {
      return request<Appearance>(`${API_PREFIX}/settings/appearance`)
    },
    saveAppearance(input) {
      return request<Appearance>(`${API_PREFIX}/settings/appearance`, {
        method: 'PUT',
        body: input as unknown as BodyInit,
      })
    },
    getNavigation() {
      return request<NavigationSettings>(`${API_PREFIX}/settings/navigation`)
    },
    saveNavigation(hidden, reset = false, companyId) {
      return request<NavigationSettings>(`${API_PREFIX}/settings/navigation`, {
        method: 'PUT',
        body: { hidden, reset, company_id: companyId } as unknown as BodyInit,
      })
    },
    async getLegal() {
      const response = await request<{ documents: LegalDocumentRow[] }>(`${API_PREFIX}/settings/legal`)
      return response.documents ?? []
    },
    getSecurity() {
      return request<SecurityInfo>(`${API_PREFIX}/settings/security`)
    },
    async changePassword(currentPassword, password, confirmation) {
      const response = await request<{ token: string }>(`${API_PREFIX}/settings/security/password`, {
        method: 'PUT',
        body: {
          current_password: currentPassword,
          password,
          password_confirmation: confirmation,
        } as unknown as BodyInit,
      })
      return response.token
    },
    async listSessions() {
      const response = await request<{ sessions: StaffSession[] }>(`${API_PREFIX}/settings/security/sessions`)
      return response.sessions ?? []
    },
    revokeSession(id) {
      return request<void>(`${API_PREFIX}/settings/security/sessions/${encodeURIComponent(id)}`, {
        method: 'DELETE',
      })
    },
    getProfile() {
      return request<ProfileInfo>(`${API_PREFIX}/settings/profile`)
    },
    saveProfile(name, locale) {
      return request<ProfileInfo>(`${API_PREFIX}/settings/profile`, {
        method: 'PUT',
        body: { name, locale } as unknown as BodyInit,
      })
    },
    deleteProfile(password) {
      return request<void>(`${API_PREFIX}/settings/profile`, {
        method: 'DELETE',
        body: { password } as unknown as BodyInit,
      })
    },
    twoFactorStatus() {
      return request<TwoFactorState>(`${API_PREFIX}/auth/two-factor/status`)
    },
    async confirmTwoFactor(otpId, code) {
      await request<null>(`${API_PREFIX}/auth/two-factor/confirm`, {
        method: 'POST',
        body: { otp_id: otpId, code } as unknown as BodyInit,
      })
    },
  }
}

async function readPayload(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text) return null
  try {
    return JSON.parse(text) as unknown
  } catch {
    return text
  }
}

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) return message
  }
  return `Settings request failed (${status}).`
}

function errorCode(payload: unknown): string {
  if (payload && typeof payload === 'object' && 'code' in payload) {
    const code = (payload as { code?: unknown }).code
    if (typeof code === 'string') return code
  }
  return ''
}

function fieldErrors(payload: unknown): Record<string, string[]> {
  if (!payload || typeof payload !== 'object' || !('errors' in payload)) return {}
  const raw = (payload as { errors?: unknown }).errors
  if (!raw || typeof raw !== 'object') return {}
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

export const settingsApi: SettingsApi = createSettingsApi()
