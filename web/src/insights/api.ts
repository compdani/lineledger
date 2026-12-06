import { clientFor } from '@/auth/clients'

/**
 * Daily insights: history + the per-user dashboard preference.
 *
 * GET /api/lineledger/companies/{slug}/insights
 * GET /api/lineledger/companies/{slug}/insights/today
 * PUT /api/lineledger/companies/{slug}/insights/preference
 */

const API_PREFIX = '/api/lineledger'

export interface InsightCTA {
  route: string
  label: string
}

export interface InsightRow {
  id: string
  date: string
  type: string
  source: 'ai' | 'template'
  headline: string
  body: string
  facts?: Record<string, unknown> | null
  category?: string
  category_label?: string
  cta?: InsightCTA | null
}

export interface HealthValue {
  cents: number
  display: string
}

export interface RatioValue {
  value: number | null
  display: string
}

export interface InsightHealth {
  period: {
    revenue_cents: HealthValue
    net_income_cents: HealthValue
    cash_cents: HealthValue
    current_assets_cents: HealthValue
    current_liabilities_cents: HealthValue
  }
  ratios: {
    gross_margin: RatioValue
    net_margin: RatioValue
    current_ratio: RatioValue
    cash_runway_months: RatioValue
    dso_days: RatioValue
  }
  has_data: boolean
}

export interface InsightHistory {
  insights: InsightRow[]
  total: number
  page: number
  per_page: number
  has_more: boolean
  show_on_dashboard: boolean
  ai_narration?: boolean
  ai_narration_available?: boolean
  dismiss_keys: string[]
  health: InsightHealth
}

export interface TodayInsight {
  insight: InsightRow | null
  enabled: boolean
  dismiss_keys?: string[]
}

export interface InsightsApi {
  history(slug: string, page?: number): Promise<InsightHistory>
  today(slug: string): Promise<TodayInsight>
  setShowOnDashboard(slug: string, show: boolean): Promise<{ show_on_dashboard: boolean }>
  setAINarration(slug: string, enabled: boolean): Promise<{ ai_narration: boolean }>
}

export interface InsightsApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class InsightsApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'InsightsApiError'
    this.status = status
  }
}

export function createInsightsApi(options: InsightsApiOptions = {}): InsightsApi {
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
    const response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    if (!response.ok) {
      let message = response.statusText
      try {
        const payload = (await response.json()) as { message?: string }
        if (payload?.message) message = payload.message
      } catch {
        // Non-JSON error body.
      }
      throw new InsightsApiError(response.status, message)
    }
    if (response.status === 204) return undefined as T
    return (await response.json()) as T
  }

  return {
    history: (slug, page = 1) =>
      request<InsightHistory>(
        `${API_PREFIX}/companies/${encodeURIComponent(slug)}/insights?page=${Math.max(1, Math.trunc(page))}`,
      ),
    today: (slug) =>
      request<TodayInsight>(`${API_PREFIX}/companies/${encodeURIComponent(slug)}/insights/today`),
    setShowOnDashboard: (slug, show) =>
      request<{ show_on_dashboard: boolean }>(
        `${API_PREFIX}/companies/${encodeURIComponent(slug)}/insights/preference`,
        { method: 'PUT', body: JSON.stringify({ show_on_dashboard: show }) },
      ),
    setAINarration: (slug, enabled) =>
      request<{ ai_narration: boolean }>(
        `${API_PREFIX}/companies/${encodeURIComponent(slug)}/insights/ai-narration`,
        { method: 'PUT', body: JSON.stringify({ ai_narration: enabled }) },
      ),
  }
}

export const insightsApi: InsightsApi = createInsightsApi()
