import { clientFor } from '@/auth/clients'

/**
 * Site-admin console and support desk API. Mirrors internal/admin: every admin
 * request is gated on the live site_admin flag plus a fresh two-factor step-up;
 * a 403 recent_auth_required redirects to the shared step-up screen.
 */

const PREFIX = '/api/lineledger/admin'
const SUPPORT_PREFIX = '/api/lineledger/support'

export class AdminApiError extends Error {
  readonly status: number
  readonly code: string
  readonly fields: Record<string, string[]>

  constructor(status: number, message: string, code = '', fields: Record<string, string[]> = {}) {
    super(message)
    this.name = 'AdminApiError'
    this.status = status
    this.code = code
    this.fields = fields
  }
}

export interface AdminDashboard {
  users: number
  site_admins: number
  companies: number
  deleted_companies: number
  registrations_enabled: boolean
  maintenance_mode: boolean
  disabled_sections: string[]
  mail_configured: boolean
  support_enabled: boolean
}

export interface AdminUser {
  id: string
  name: string
  email: string
  site_admin: boolean
  verified: boolean
  active: boolean
  disabled_at?: string
  disabled_by?: string
  disabled_reason?: string
  two_factor: boolean
  companies: number
  created: string
}

export interface AdminUserList {
  users: AdminUser[]
  total: number
  page: number
  per_page: number
}

export interface AdminCompany {
  id: string
  name: string
  slug: string
  owner: string
  owner_email: string
  members: number
  created: string
  deleted_at?: string
  address_country?: string
  payroll_admin_enabled_at?: string
  payroll_admin_enabled_by?: string
}

export interface AdminCompanyList {
  companies: AdminCompany[]
  total: number
  page: number
  per_page: number
}

export interface AdminCompanyDetail {
  company: AdminCompany
  purge_confirm: string
}

export interface SecurityRow {
  id: string
  recorded_at: string
  event: string
  who: string
  company: string
  company_id?: string
  ip_address: string
}

export interface AdminSecurity {
  tiles: Record<string, number>
  trend: Record<string, number>
  anomalies: string[]
  logs: SecurityRow[]
  total: number
  page: number
  per_page: number
  events: string[]
  companies: Array<{ id: string; name: string }>
}

export interface SiteSettings {
  registrations_enabled: boolean
  maintenance_mode: boolean
  disabled_sections: string[]
  sections?: Array<{ value: string; label: string }>
}

export interface MailSettings {
  configured: boolean
  host: string
  port: number
  username: string
  has_password: boolean
  from_address: string
  from_name: string
  tls: boolean
  status: string
}

export interface SupportTicket {
  id: string
  subject: string
  type: string
  type_label: string
  status: string
  status_label: string
  user_id: string
  user_name: string
  user_email: string
  company_id?: string
  company_name?: string
  unread: number
  last_activity_at: string
  created_at: string
}

export interface SupportMessage {
  id: string
  from_admin: boolean
  body: string
  author_name: string
  read_at?: string
  created_at: string
}

export interface SupportThread {
  ticket: SupportTicket
  messages: SupportMessage[]
}

export interface SupportTicketList {
  tickets: SupportTicket[]
  total: number
  page: number
  per_page: number
}

export interface AdminApi {
  dashboard(): Promise<AdminDashboard>
  users(query: { q?: string; status?: string; page?: number }): Promise<AdminUserList>
  updateUser(id: string, input: { name: string; email: string }): Promise<AdminUser>
  toggleSiteAdmin(id: string, siteAdmin: boolean): Promise<AdminUser>
  verifyEmail(id: string): Promise<AdminUser>
  resendVerification(id: string): Promise<void>
  sendPasswordReset(id: string): Promise<void>
  resetTwoFactor(id: string): Promise<void>
  disableUser(id: string, reason: string): Promise<AdminUser>
  enableUser(id: string): Promise<AdminUser>
  security(query: { event?: string; company?: string; q?: string; page?: number }): Promise<AdminSecurity>
  settings(): Promise<SiteSettings>
  saveSettings(input: SiteSettings): Promise<SiteSettings>
  mail(): Promise<MailSettings>
  saveMail(input: Partial<MailSettings> & { password?: string }): Promise<MailSettings>
  testMail(): Promise<{ sent: boolean; to: string }>
  forgetMail(): Promise<MailSettings>
  companies(query: { q?: string; status?: string; page?: number }): Promise<AdminCompanyList>
  company(id: string): Promise<AdminCompanyDetail>
  deleteCompany(id: string): Promise<AdminCompany>
  restoreCompany(id: string): Promise<AdminCompany>
  purgeCompany(id: string, name: string): Promise<void>
  /** Site admin only: erase the company's books, keeping the company, members and backups. */
  wipeCompany(id: string, name: string, confirm: string): Promise<{ wiped: boolean; rows: number; file_cleanup_pending?: boolean }>
  payrollOverride(id: string, enabled: boolean): Promise<AdminCompany>
  support(query: { q?: string; status?: string; page?: number }): Promise<SupportTicketList>
  supportTicket(id: string): Promise<SupportThread>
  supportReply(id: string, body: string): Promise<SupportThread>
  resolveTicket(id: string): Promise<SupportThread>
  myTickets(): Promise<SupportTicketList>
  openTicket(input: { subject: string; type: string; body: string }): Promise<SupportTicket>
  myTicket(id: string): Promise<SupportThread>
  myReply(id: string, body: string): Promise<SupportThread>
}

export interface AdminApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

function queryString(params: Record<string, string | number | undefined>): string {
  const query = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== '') query.set(key, String(value))
  }
  const text = query.toString()
  return text ? `?${text}` : ''
}

export function createAdminApi(options: AdminApiOptions = {}): AdminApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) return options.token()
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers = new Headers({ Accept: 'application/json' })
    const token = staffToken()
    if (token) headers.set('Authorization', `Bearer ${token}`)
    let payload: string | undefined
    if (body !== undefined) {
      headers.set('Content-Type', 'application/json')
      payload = JSON.stringify(body)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { method, headers, body: payload })
    } catch {
      throw new AdminApiError(0, 'Could not reach Juniper Tally.', 'network')
    }
    const data = await response.json().catch(() => null)
    if (!response.ok) {
      const record = data && typeof data === 'object' ? (data as Record<string, unknown>) : {}
      const dataObj = record.data && typeof record.data === 'object' ? (record.data as Record<string, unknown>) : {}
      const fields: Record<string, string[]> = {}
      if (record.errors && typeof record.errors === 'object') {
        for (const [field, messages] of Object.entries(record.errors as Record<string, unknown>)) {
          if (Array.isArray(messages)) fields[field] = messages.map(String)
        }
      }
      throw new AdminApiError(
        response.status,
        typeof record.message === 'string' ? record.message : 'The request failed.',
        typeof record.code === 'string' ? record.code : typeof dataObj.code === 'string' ? dataObj.code : '',
        fields,
      )
    }
    return data as T
  }

  return {
    dashboard: () => request<AdminDashboard>('GET', `${PREFIX}/dashboard`),
    users: (query) => request<AdminUserList>('GET', `${PREFIX}/users${queryString(query)}`),
    updateUser: (id, input) => request<AdminUser>('PUT', `${PREFIX}/users/${encodeURIComponent(id)}`, input),
    toggleSiteAdmin: (id, siteAdmin) =>
      request<AdminUser>('POST', `${PREFIX}/users/${encodeURIComponent(id)}/site-admin`, { site_admin: siteAdmin }),
    verifyEmail: (id) => request<AdminUser>('POST', `${PREFIX}/users/${encodeURIComponent(id)}/verify-email`),
    resendVerification: async (id) => {
      await request('POST', `${PREFIX}/users/${encodeURIComponent(id)}/resend-verification`)
    },
    sendPasswordReset: async (id) => {
      await request('POST', `${PREFIX}/users/${encodeURIComponent(id)}/password-reset`)
    },
    resetTwoFactor: async (id) => {
      await request('POST', `${PREFIX}/users/${encodeURIComponent(id)}/reset-two-factor`)
    },
    disableUser: (id, reason) =>
      request<AdminUser>('POST', `${PREFIX}/users/${encodeURIComponent(id)}/disable`, { reason }),
    enableUser: (id) => request<AdminUser>('POST', `${PREFIX}/users/${encodeURIComponent(id)}/enable`),
    security: (query) => request<AdminSecurity>('GET', `${PREFIX}/security${queryString(query)}`),
    settings: () => request<SiteSettings>('GET', `${PREFIX}/settings`),
    saveSettings: (input) => request<SiteSettings>('PUT', `${PREFIX}/settings`, input),
    mail: () => request<MailSettings>('GET', `${PREFIX}/mail`),
    saveMail: (input) => request<MailSettings>('PUT', `${PREFIX}/mail`, input),
    testMail: () => request<{ sent: boolean; to: string }>('POST', `${PREFIX}/mail/test`),
    forgetMail: () => request<MailSettings>('DELETE', `${PREFIX}/mail`),
    companies: (query) => request<AdminCompanyList>('GET', `${PREFIX}/companies${queryString(query)}`),
    company: (id) => request<AdminCompanyDetail>('GET', `${PREFIX}/companies/${encodeURIComponent(id)}`),
    deleteCompany: (id) => request<AdminCompany>('POST', `${PREFIX}/companies/${encodeURIComponent(id)}/delete`),
    restoreCompany: (id) => request<AdminCompany>('POST', `${PREFIX}/companies/${encodeURIComponent(id)}/restore`),
    purgeCompany: async (id, name) => {
      await request('POST', `${PREFIX}/companies/${encodeURIComponent(id)}/purge`, { name })
    },
    wipeCompany: (id, name, confirm) =>
      request<{ wiped: boolean; rows: number }>('POST', `${PREFIX}/companies/${encodeURIComponent(id)}/wipe`, { name, confirm }),
    payrollOverride: (id, enabled) =>
      request<AdminCompany>('POST', `${PREFIX}/companies/${encodeURIComponent(id)}/payroll-override`, { enabled }),
    support: (query) => request<SupportTicketList>('GET', `${PREFIX}/support${queryString(query)}`),
    supportTicket: (id) => request<SupportThread>('GET', `${PREFIX}/support/${encodeURIComponent(id)}`),
    supportReply: (id, body) =>
      request<SupportThread>('POST', `${PREFIX}/support/${encodeURIComponent(id)}/reply`, { body }),
    resolveTicket: (id) => request<SupportThread>('POST', `${PREFIX}/support/${encodeURIComponent(id)}/resolve`),
    myTickets: () => request<SupportTicketList>('GET', SUPPORT_PREFIX),
    openTicket: (input) => request<SupportTicket>('POST', SUPPORT_PREFIX, input),
    myTicket: (id) => request<SupportThread>('GET', `${SUPPORT_PREFIX}/${encodeURIComponent(id)}`),
    myReply: (id, body) => request<SupportThread>('POST', `${SUPPORT_PREFIX}/${encodeURIComponent(id)}/reply`, { body }),
  }
}

export const adminApi = createAdminApi()

export function isStepUpRequired(error: unknown): boolean {
  return error instanceof AdminApiError && error.status === 403 && error.message.toLowerCase().includes('confirm your identity')
}

export function adminMessage(error: unknown): string {
  if (error instanceof AdminApiError) return error.message || 'The request failed.'
  return error instanceof Error && error.message ? error.message : 'The request failed.'
}
