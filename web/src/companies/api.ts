import { clientFor } from '@/auth/clients'

/**
 * US company onboarding and settings.
 *
 * GET  /api/lineledger/company-setup
 * POST /api/lineledger/companies
 * GET  /api/lineledger/companies/{slug}/settings
 * PUT  /api/lineledger/companies/{slug}/settings
 *
 * The port is US-only; the setup options endpoint returns the 50 states plus
 * DC, the selectable home currencies, fiscal months, timezones and bases.
 */

const API_PREFIX = '/api/lineledger'

export type AccountingBasis = 'accrual' | 'cash'
export type StartMode = 'fresh' | 'import'
export type ImportMode = 'opening_balance' | 'full_history'

export interface SelectOption {
  value: string
  label: string
}

export interface RegionOption {
  code: string
  name: string
}

export interface CurrencyOption {
  code: string
  name: string
  label: string
}

export interface TimezoneOption {
  label: string
  value: string
}

export interface SetupDefaults {
  country: string
  currency_code: string
  fiscal_year_start_month: number
  accounting_basis: AccountingBasis
  timezone: string
  organization_type: string
  contribution_method: string
  industry: string
  chart_mode: ChartMode
  charges_tax: boolean
  features: Record<string, boolean>
}

export type ChartMode = 'standard' | 'copy' | 'minimal'

export interface IndustryOption {
  value: string
  label: string
  description: string
  recommended_features: Record<string, boolean>
}

export interface ChartModeOption {
  value: ChartMode
  label: string
  help: string
}

export interface SourceCompany {
  id: string
  name: string
  slug: string
}

export interface ChartAccount {
  code: string
  name: string
  subtype: string
  type: string
  description?: string
  parent_code?: string
  is_system: boolean
  locked: boolean
  default_selected: boolean
}

export interface ChartPreviewInput {
  industry: string
  chart_mode: ChartMode
  organization_type: string
  source_company_id?: string
  charges_tax: boolean
  features: Record<string, boolean>
}

export interface OrganizationTypeOption {
  value: string
  label: string
  description: string
  help: string
}

export interface ModuleOption {
  key: string
  label: string
  description: string
  default: boolean
}

export interface CompanySetupOptions {
  country: string
  country_label: string
  regions: RegionOption[]
  currencies: CurrencyOption[]
  fiscal_year_start_months: SelectOption[]
  timezones: TimezoneOption[]
  region_timezones: Record<string, string>
  accounting_bases: SelectOption[]
  organization_types: OrganizationTypeOption[]
  modules: ModuleOption[]
  industries: IndustryOption[]
  chart_modes: ChartModeOption[]
  source_companies: SourceCompany[]
  sections?: Record<string, boolean>
  defaults: SetupDefaults
}

export interface CompanyView {
  id: string
  name: string
  slug: string
  country: string
  region: string
  currency_code: string
  fiscal_year_start_month: number
  timezone: string
  accounting_basis: AccountingBasis
  industry: string
  setup_completed_at: string
  updated: string
  capabilities: Record<string, boolean>
}

export interface CreatedCompany extends CompanyView {
  next: string
}

export interface CompanySettings extends CompanyView {
  lock_date: string
  lock_mode?: string
  warn_date: string
  auto_apply_customer_credits?: boolean
  warn_duplicate_bill_no?: boolean
  require_two_factor?: boolean
  agentic_writes?: boolean
  organization_type?: string
  contribution_method?: string
  features_employees?: boolean
  features_inventory?: boolean
  features_fixed_assets?: boolean
  features_payroll?: boolean
  features_estimates?: boolean
  features_sales_orders?: boolean
  features_purchase_orders?: boolean
  features_recurring_invoices?: boolean
  features_recurring_bills?: boolean
  features_classes?: boolean
  features_locations?: boolean
  features_budgets?: boolean
  features_membership?: boolean
  features_fundraising?: boolean
  features_funds?: boolean
  mcp_writes_available?: boolean
  legal_name?: string
  phone?: string
  email?: string
  website?: string
  address_line1?: string
  address_city?: string
  cheque_offset_x?: number | null
  cheque_offset_y?: number | null
  sections?: Record<string, boolean>
  can_write?: boolean
  brand_name?: string
  brand_initials?: string
  brand_text_color?: string
  brand_background_color?: string
  document_logo_max_height?: number
  logo_url?: string
  document_logo_url?: string
}

export interface CreateCompanyPayload {
  name: string
  region?: string
  currency_code?: string
  fiscal_year_start_month?: number
  timezone?: string
  accounting_basis?: AccountingBasis
  start_mode?: StartMode
  import_mode?: ImportMode
  start_date?: string
  industry?: string
  chart_mode?: ChartMode
  source_company_id?: string
  selected_accounts?: string[]
  charges_tax?: boolean
  tax_number?: string
  organization_type?: string
  contribution_method?: string
  features_employees?: boolean
  features_inventory?: boolean
  features_fixed_assets?: boolean
  features_payroll?: boolean
  features_estimates?: boolean
  features_sales_orders?: boolean
  features_purchase_orders?: boolean
  features_recurring_invoices?: boolean
  features_recurring_bills?: boolean
  features_classes?: boolean
  features_locations?: boolean
  features_budgets?: boolean
  features_membership?: boolean
  features_fundraising?: boolean
}

export interface UpdateCompanySettingsPayload {
  name?: string
  region?: string
  currency_code?: string
  fiscal_year_start_month?: number
  timezone?: string
  accounting_basis?: AccountingBasis
  lock_date?: string
  lock_mode?: string
  warn_date?: string
  auto_apply_customer_credits?: boolean
  warn_duplicate_bill_no?: boolean
  require_two_factor?: boolean
  agentic_writes?: boolean
  organization_type?: string
  contribution_method?: string
  features_employees?: boolean
  features_inventory?: boolean
  features_fixed_assets?: boolean
  features_payroll?: boolean
  features_estimates?: boolean
  features_sales_orders?: boolean
  features_purchase_orders?: boolean
  features_recurring_invoices?: boolean
  features_recurring_bills?: boolean
  features_classes?: boolean
  features_locations?: boolean
  features_budgets?: boolean
  features_membership?: boolean
  features_fundraising?: boolean
  features_funds?: boolean
  legal_name?: string
  phone?: string
  email?: string
  website?: string
  address_line1?: string
  address_city?: string
  cheque_offset_x?: number | null
  cheque_offset_y?: number | null
  expected_updated: string
}

export interface SaveLease {
  token: string
  version: string
}

export interface MembershipRow {
  id: string
  name: string
  display_name: string
  slug: string
  role: string
  role_label: string
  is_current: boolean
  is_personal: boolean
  can_edit: boolean
  can_delete: boolean
}

export interface SwitchResult {
  next: string
}

export interface CompanyApi {
  setupOptions(): Promise<CompanySetupOptions>
  chartPreview(input: ChartPreviewInput): Promise<ChartAccount[]>
  createCompany(payload: CreateCompanyPayload): Promise<CreatedCompany>
  listCompanies(): Promise<MembershipRow[]>
  switchCompany(slug: string, from?: string): Promise<SwitchResult>
  deleteCompany(slug: string, name: string): Promise<void>
  getSettings(slug: string): Promise<CompanySettings>
  restartOnboarding(slug: string, version: string, lease?: SaveLease): Promise<{ updated: string }>
  updateSettings(
    slug: string,
    payload: UpdateCompanySettingsPayload,
    lease?: SaveLease,
  ): Promise<CompanySettings>
}

export interface CompanyApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class CompanyApiError extends Error {
  readonly status: number
  readonly payload: unknown
  readonly fields: Record<string, string[]>

  constructor(
    status: number,
    message: string,
    payload: unknown = null,
    fields: Record<string, string[]> = {},
  ) {
    super(message)
    this.name = 'CompanyApiError'
    this.status = status
    this.payload = payload
    this.fields = fields
  }
}

function settingsPath(slug: string): string {
  return `${API_PREFIX}/companies/${encodeURIComponent(slug)}/settings`
}

export function createCompanyApi(options: CompanyApiOptions = {}): CompanyApi {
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
    setupOptions() {
      return request<CompanySetupOptions>(`${API_PREFIX}/company-setup`)
    },
    async chartPreview(input) {
      const response = await request<{ accounts: ChartAccount[] }>(`${API_PREFIX}/company-setup/chart-preview`, {
        method: 'POST',
        body: input as unknown as BodyInit,
      })
      return response.accounts ?? []
    },
    createCompany(payload) {
      return request<CreatedCompany>(`${API_PREFIX}/companies`, {
        method: 'POST',
        body: payload as unknown as BodyInit,
      })
    },
    async listCompanies() {
      const response = await request<{ companies: MembershipRow[] }>(`${API_PREFIX}/settings/companies`)
      return response.companies ?? []
    },
    switchCompany(slug, from) {
      return request<SwitchResult>(`${API_PREFIX}/companies/${encodeURIComponent(slug)}/switch`, {
        method: 'POST',
        body: { from: from ?? '' } as unknown as BodyInit,
      })
    },
    async deleteCompany(slug, name) {
      await request<null>(`${API_PREFIX}/companies/${encodeURIComponent(slug)}`, {
        method: 'DELETE',
        body: { name } as unknown as BodyInit,
      })
    },
    getSettings(slug) {
      return request<CompanySettings>(settingsPath(slug))
    },
    restartOnboarding(slug, version, lease) {
      return request<{ updated: string }>(`${settingsPath(slug)}/restart-onboarding`, {
        method: 'POST',
        headers: lease ? { 'X-Edit-Lock-Token': lease.token, 'X-Edit-Lock-Version': lease.version } : {},
        body: { expected_updated: version } as unknown as BodyInit,
      })
    },
    updateSettings(slug, payload, lease) {
      const headers: Record<string, string> = {}
      if (lease) {
        headers['X-Edit-Lock-Token'] = lease.token
        headers['X-Edit-Lock-Version'] = lease.version
      }
      return request<CompanySettings>(settingsPath(slug), {
        method: 'PUT',
        headers,
        body: payload as unknown as BodyInit,
      })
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
  return `Company request failed (${status}).`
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

export const companyApi: CompanyApi = createCompanyApi()
