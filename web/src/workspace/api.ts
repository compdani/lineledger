import { clientFor } from '@/auth/clients'

/**
 * Staff workspace API for the dashboard, section-aware navigation and global
 * search. Mirrors internal/web/workspace.go and internal/web/global_search.go:
 * every request is company-scoped and gated by the caller's live section
 * access. Amounts are exact integer cents on the wire.
 */

const API_PREFIX = '/api/lineledger/companies'
export const navigationUpdatedEvent = 'workspace-navigation-updated'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export class WorkspaceApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly payload?: unknown,
  ) {
    super(message)
    this.name = 'WorkspaceApiError'
  }
}

export interface DashboardAccount {
  id: number
  code: string
  name: string
  subtype: string
  balance_cents: number
  active: boolean
  currency?: string
}

export interface DashboardCash {
  cents: number
  change_pct: number | null
  accounts: DashboardAccount[]
}

export interface DashboardBalance {
  cents: number
  count?: number
  overdue_cents: number
  due_this_week?: number
}

export interface DashboardProfit {
  mtd_income_cents: number
  mtd_expense_cents: number
  mtd_net_cents: number
  mtd_change_pct: number | null
  ytd_income_cents: number
  ytd_expense_cents: number
  ytd_net_cents: number
  ytd_start: string
}

export interface DashboardActivity {
  kind: string
  id: number
  label: string
  date: string
  cents: number
  direction: 'in' | 'out' | string
  url: string
}

export interface DashboardShortcut {
  key: string
  label: string
  path: string
}

export interface DashboardImport {
  id: string
  current_step: number
  status: string
}

export interface OnboardingTip {
  key: string
  title: string
  body: string
  link?: string
  link_label?: string
}

export interface DashboardOnboarding {
  enabled: boolean
  dismissed: boolean
  completed: string[]
  tips: OnboardingTip[]
}

export type OnboardingAction = { dismiss: true } | { tip: string; completed: boolean }

export interface DashboardCashMonth {
  label: string
  inflow_cents: number
  outflow_cents: number
}

export interface Dashboard {
  as_of: string
  currency_code: string
  sections: Record<string, boolean>
  quickbooks_import?: DashboardImport
  onboarding?: DashboardOnboarding
  cash_flow?: DashboardCashMonth[]
  nonprofit?: boolean
  cash?: DashboardCash
  accounts_receivable?: DashboardBalance
  accounts_payable?: DashboardBalance
  profit?: DashboardProfit
  recent: DashboardActivity[]
  shortcuts: DashboardShortcut[]
}

export interface NavigationItem {
  key: string
  icon?: string
  label: string
  path: string
}

export interface NavigationGroup {
  key: string
  label: string
  items: NavigationItem[]
}

export interface Navigation {
  groups: NavigationGroup[]
  company_display_name?: string
  company_initials?: string
  company_text_color?: string
  company_background_color?: string
  company_logo_url?: string
  has_hidden?: boolean
  support_enabled?: boolean
  support_unread?: number
}

export interface SearchResult {
  type: string
  label: string
  secondary?: string
  meta?: string
  amount_cents?: number
  amount_display?: string
  path: string
}

export interface SearchGroup {
  key: string
  label: string
  results: SearchResult[]
}

export interface SearchResponse {
  query: string
  groups: SearchGroup[]
}

export interface WorkspaceApi {
  dashboard(company: string, signal?: AbortSignal): Promise<Dashboard>
  dismissImportBanner(company: string): Promise<void>
  updateOnboarding(company: string, action: OnboardingAction): Promise<DashboardOnboarding>
  navigation(company: string, all?: boolean): Promise<Navigation>
  search(company: string, query: string, signal?: AbortSignal): Promise<SearchResponse>
}

export function createWorkspaceApi(
  fetchImpl: typeof fetch = (...args) => globalThis.fetch(...args),
  token = () => clientFor('staff').authStore.token,
): WorkspaceApi {
  async function request(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<Response> {
    const headers = new Headers({ Accept: 'application/json' })
    if (body !== undefined) headers.set('Content-Type', 'application/json')
    const bearer = token()
    if (bearer) headers.set('Authorization', `Bearer ${bearer}`)
    let response: Response
    try {
      response = await fetchImpl(path, {
        method,
        headers,
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
        signal,
      })
    } catch (error) {
      if (signal?.aborted) throw error
      throw new WorkspaceApiError(0, 'Could not reach Juniper Tally.')
    }
    if (!response.ok) {
      const payload = await response.json().catch(() => null)
      const message = payload && typeof payload === 'object' && 'message' in payload
        ? String((payload as { message?: unknown }).message ?? '')
        : ''
      throw new WorkspaceApiError(response.status, message || 'The workspace request failed.', payload)
    }
    return response
  }

  async function json<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    return (await request(method, path, body, signal)).json() as Promise<T>
  }

  return {
    dashboard: (company, signal) => json<Dashboard>('GET', `${companyBase(company)}/dashboard`, undefined, signal),
    dismissImportBanner: async (company) => {
      await request('POST', `${companyBase(company)}/dashboard/actions/dismiss-import-banner`)
    },
    updateOnboarding: (company, action) => json<DashboardOnboarding>('PUT', `${companyBase(company)}/dashboard/actions/onboarding`, action),
    navigation: (company, all) => json<Navigation>('GET', `${companyBase(company)}/navigation${all ? '?all=1' : ''}`),
    search: (company, query, signal) =>
      json<SearchResponse>('GET', `${companyBase(company)}/search?q=${encodeURIComponent(query)}`, undefined, signal),
  }
}

export const workspaceApi = createWorkspaceApi()

export function workspaceMessage(error: unknown): string {
  if (error instanceof WorkspaceApiError) {
    return error.message || 'The workspace request failed.'
  }
  return error instanceof Error && error.message ? error.message : 'The workspace request failed.'
}
