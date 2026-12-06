import { clientFor } from '@/auth/clients'

/**
 * Staff nonprofit API.
 *
 * Donations: GET/POST /api/lineledger/companies/{slug}/donations
 *            GET/PUT /{id}, POST /{id}/actions/post|void, GET /options
 * Grants:    the same shape under /grants, plus POST /{id}/actions/recognize
 * Members:   /members with actions bill-dues and renew
 * Levels:    /membership-levels under the settings Lists section
 *
 * Money is always integer cents. Dates are ISO YYYY-MM-DD.
 */

const API_PREFIX = '/api/lineledger/companies'

export interface Lease {
  token: string
  version: string
}

export interface ContactChoice {
  id: number
  display_name: string
  is_donor?: boolean
  is_customer?: boolean
}

export interface AccountChoice {
  id: number
  code: string
  name: string
}

export interface FundChoice {
  id: number
  name: string
}

export interface Page<T> {
  items: T[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface Donation {
  id: number
  record_id: string
  contact_id?: number
  contact_name?: string
  donation_no: string
  status: 'draft' | 'posted' | 'void'
  gift_type: 'cash' | 'in_kind'
  donation_date: string
  amount_cents: number
  currency_code?: string
  is_restricted: boolean
  fund_id?: number
  fund_name?: string
  restriction_note?: string
  deposit_to_account_id?: number
  revenue_account_id?: number
  deferred_account_id?: number
  journal_entry_id?: number
  notes?: string
  posted_at?: string
  voided_at?: string
}

export interface DonationPayload {
  contact_id: number | null
  gift_type: string
  donation_date: string
  amount_cents: number
  is_restricted: boolean
  fund_id: number | null
  restriction_note: string
  deposit_to_account_id: number | null
  revenue_account_id: number | null
  deferred_account_id: number | null
  notes: string
}

export interface DonationOptions {
  donors: ContactChoice[]
  deposit_accounts: AccountChoice[]
  income_accounts: AccountChoice[]
  liability_accounts: AccountChoice[]
  funds: FundChoice[]
  tracks_funds: boolean
  uses_deferral_method: boolean
  next_no: string
  today?: string
}

export interface Grant {
  id: number
  record_id: string
  funder_contact_id?: number
  funder_name?: string
  grant_no: string
  name: string
  status: 'draft' | 'active' | 'completed' | 'void'
  award_amount_cents: number
  currency_code?: string
  is_restricted: boolean
  fund_id?: number
  fund_name?: string
  period_start?: string
  period_end?: string
  receivable_on_award: boolean
  deposit_to_account_id?: number
  deferred_account_id?: number
  revenue_account_id?: number
  recognition_method: string
  recognized_to_date_cents: number
  deferred_balance_cents: number
  straight_line_amount_cents: number
  award_journal_entry_id?: number
  notes?: string
  posted_at?: string
  voided_at?: string
  recognitions: GrantRecognition[]
}

export interface GrantRecognition {
  id: number
  recognition_date: string
  amount_cents: number
  memo?: string
  journal_entry_id?: number
  voided_at?: string
}

export interface GrantPayload {
  funder_contact_id: number | null
  name: string
  award_amount_cents: number
  is_restricted: boolean
  fund_id: number | null
  period_start: string
  period_end: string
  receivable_on_award: boolean
  deposit_to_account_id: number | null
  deferred_account_id: number | null
  revenue_account_id: number | null
  recognition_method: string
  notes: string
}

export interface GrantOptions {
  funders: ContactChoice[]
  asset_accounts: AccountChoice[]
  liability_accounts: AccountChoice[]
  income_accounts: AccountChoice[]
  funds: FundChoice[]
  tracks_funds: boolean
  uses_deferral_method: boolean
  next_no: string
  today?: string
}

export interface MemberInvoice {
  id: number
  invoice_no: string
  invoice_date: string
  status: string
  total_cents: number
  balance_cents: number
}

export interface Member {
  id: number
  record_id: string
  contact_id?: number
  contact_name?: string
  membership_level_id?: number
  level_name?: string
  member_no: string
  joined_on?: string
  started_on?: string
  expires_on?: string
  dues_cents: number | null
  effective_dues_cents: number
  auto_renew: boolean
  recurring_document_id?: string
  next_renewal_date?: string
  cancelled_at?: string
  notes?: string
  is_active: boolean
  effective_status: 'active' | 'lapsed' | 'expired' | 'cancelled'
  open_dues_cents: number
  invoices: MemberInvoice[]
}

export interface MemberPayload {
  contact_id: number
  membership_level_id: number | null
  joined_on: string
  started_on: string
  expires_on: string
  dues_cents: number | null
  auto_renew: boolean
  notes: string
  is_active: boolean
}

export interface NewContactPayload {
  display_name: string
  company_name: string
  email: string
  phone: string
  billing_line1: string
  billing_line2: string
  billing_city: string
  billing_region: string
  billing_postal_code: string
  billing_country: string
  is_customer: boolean
  active: boolean
}

export interface MemberOptions {
  contacts: ContactChoice[]
  levels: { id: number; name: string; default_dues_cents: number }[]
  next_no: string
  today?: string
}

export interface MembershipLevel {
  id: number
  record_id: string
  name: string
  default_dues_cents: number
  billing_frequency: string
  revenue_account_id?: number
  revenue_account_name?: string
  default_terms_id?: number
  default_tax_code_id?: number
  is_active: boolean
  member_count: number
}

export interface MembershipLevelPayload {
  name: string
  default_dues_cents: number
  billing_frequency: string
  revenue_account_id: number | null
  default_terms_id: number | null
  default_tax_code_id: number | null
  is_active: boolean
}

export interface MembershipLevelOptions {
  income_accounts: AccountChoice[]
  payment_terms: { id: number; name: string }[]
  tax_codes: { id: number; name: string; code: string }[]
}

export interface NonprofitApi {
  donations: {
    list(slug: string, filters?: { q?: string; status?: string; page?: number }): Promise<Page<Donation>>
    options(slug: string): Promise<DonationOptions>
    get(slug: string, id: number): Promise<Donation>
    create(slug: string, payload: DonationPayload): Promise<Donation>
    update(slug: string, id: number, payload: DonationPayload, lease?: Lease): Promise<Donation>
    post(slug: string, id: number, lease?: Lease): Promise<Donation>
    void(slug: string, id: number, lease?: Lease): Promise<Donation>
  }
  grants: {
    list(slug: string, filters?: { q?: string; status?: string; page?: number }): Promise<Page<Grant>>
    options(slug: string): Promise<GrantOptions>
    get(slug: string, id: number): Promise<Grant>
    create(slug: string, payload: GrantPayload): Promise<Grant>
    update(slug: string, id: number, payload: GrantPayload, lease?: Lease): Promise<Grant>
    post(slug: string, id: number, lease?: Lease): Promise<Grant>
    recognize(slug: string, id: number, payload: { amount_cents: number; date: string; memo: string }, lease?: Lease): Promise<Grant>
    void(slug: string, id: number, lease?: Lease): Promise<Grant>
  }
  members: {
    list(slug: string, filters?: { q?: string; inactive?: boolean; page?: number }): Promise<Page<Member>>
    options(slug: string): Promise<MemberOptions>
    get(slug: string, id: number): Promise<Member>
    create(slug: string, payload: MemberPayload, contact: NewContactPayload | null, lease?: Lease): Promise<Member>
    update(slug: string, id: number, payload: MemberPayload, lease?: Lease): Promise<Member>
    billDues(slug: string, id: number, lease?: Lease): Promise<{ id: number; invoice_no: string }>
    renew(slug: string, id: number, lease?: Lease): Promise<Member>
  }
  levels: {
    list(slug: string): Promise<MembershipLevel[]>
    options(slug: string): Promise<MembershipLevelOptions>
    create(slug: string, payload: MembershipLevelPayload): Promise<MembershipLevel>
    update(slug: string, id: number, payload: MembershipLevelPayload, lease?: Lease): Promise<MembershipLevel>
  }
}

export class NonprofitApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'NonprofitApiError'
    this.status = status
    this.payload = payload
  }
}

export interface NonprofitApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

function base(slug: string, resource: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/${resource}`
}

export function createNonprofitApi(options: NonprofitApiOptions = {}): NonprofitApi {
  const baseURL = options.baseUrl ?? ''

  function token(): string | null {
    return options.token ? options.token() : clientFor('staff').authStore.token || null
  }

  async function request<T>(
    path: string,
    init: { method?: string; body?: unknown; headers?: HeadersInit } = {},
    lease?: Lease,
  ): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const bearer = token()
    if (bearer) headers.set('Authorization', `Bearer ${bearer}`)
    if (lease?.token) {
      headers.set('X-Edit-Lock-Token', lease.token)
      headers.set('X-Edit-Lock-Version', lease.version)
    }
    let body: BodyInit | undefined
    if (init.body !== undefined && init.body !== null) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(init.body)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { method: init.method, headers, body })
    } catch {
      throw new NonprofitApiError(0, 'Could not reach LineLedger.')
    }
    if (!response.ok) {
      const payload = await response.json().catch(() => null)
      const message = payload?.message || 'The request could not be completed.'
      throw new NonprofitApiError(response.status, message, payload)
    }
    if (response.status === 204) return undefined as T
    return (await response.json()) as T
  }

  function itemPath(slug: string, resource: string, id: number): string {
    return `${base(slug, resource)}/${encodeURIComponent(String(id))}`
  }

  function listQuery(filters: Record<string, string | boolean | undefined>): string {
    const params = new URLSearchParams()
    for (const [key, value] of Object.entries(filters)) {
      if (value === undefined || value === '' || value === false) continue
      params.set(key, value === true ? '1' : value)
    }
    const encoded = params.toString()
    return encoded ? `?${encoded}` : ''
  }

  return {
    donations: {
      list: (slug, filters = {}) =>
        request<Page<Donation>>(`${base(slug, 'donations')}${listQuery({ q: filters.q, status: filters.status, page: filters.page ? String(filters.page) : undefined })}`),
      options: (slug) => request<DonationOptions>(`${base(slug, 'donations')}/options`),
      get: (slug, id) => request<Donation>(itemPath(slug, 'donations', id)),
      create: (slug, payload) => request<Donation>(base(slug, 'donations'), { method: 'POST', body: payload }),
      update: (slug, id, payload, lease) =>
        request<Donation>(itemPath(slug, 'donations', id), { method: 'PUT', body: payload }, lease),
      post: (slug, id, lease) => request<Donation>(`${itemPath(slug, 'donations', id)}/actions/post`, { method: 'POST' }, lease),
      void: (slug, id, lease) => request<Donation>(`${itemPath(slug, 'donations', id)}/actions/void`, { method: 'POST' }, lease),
    },
    grants: {
      list: (slug, filters = {}) =>
        request<Page<Grant>>(`${base(slug, 'grants')}${listQuery({ q: filters.q, status: filters.status, page: filters.page ? String(filters.page) : undefined })}`),
      options: (slug) => request<GrantOptions>(`${base(slug, 'grants')}/options`),
      get: (slug, id) => request<Grant>(itemPath(slug, 'grants', id)),
      create: (slug, payload) => request<Grant>(base(slug, 'grants'), { method: 'POST', body: payload }),
      update: (slug, id, payload, lease) =>
        request<Grant>(itemPath(slug, 'grants', id), { method: 'PUT', body: payload }, lease),
      post: (slug, id, lease) => request<Grant>(`${itemPath(slug, 'grants', id)}/actions/post`, { method: 'POST' }, lease),
      recognize: (slug, id, payload, lease) =>
        request<Grant>(`${itemPath(slug, 'grants', id)}/actions/recognize`, { method: 'POST', body: payload }, lease),
      void: (slug, id, lease) => request<Grant>(`${itemPath(slug, 'grants', id)}/actions/void`, { method: 'POST' }, lease),
    },
    members: {
      list: (slug, filters = {}) =>
        request<Page<Member>>(`${base(slug, 'membership-members')}${listQuery({ q: filters.q, inactive: filters.inactive, page: filters.page ? String(filters.page) : undefined })}`),
      options: (slug) => request<MemberOptions>(`${base(slug, 'membership-members')}/options`),
      get: (slug, id) => request<Member>(itemPath(slug, 'membership-members', id)),
      create: (slug, payload, contact, lease) =>
        request<Member>(base(slug, 'membership-members'), {
          method: 'POST',
          body: contact ? { ...payload, new_contact: contact } : payload,
        }, lease),
      update: (slug, id, payload, lease) =>
        request<Member>(itemPath(slug, 'membership-members', id), { method: 'PUT', body: payload }, lease),
      billDues: (slug, id, lease) =>
        request<{ id: number; invoice_no: string }>(`${itemPath(slug, 'membership-members', id)}/actions/bill-dues`, { method: 'POST' }, lease),
      renew: (slug, id, lease) =>
        request<Member>(`${itemPath(slug, 'membership-members', id)}/actions/renew`, { method: 'POST' }, lease),
    },
    levels: {
      list: async (slug) => (await request<Page<MembershipLevel>>(base(slug, 'membership-levels'))).items,
      options: (slug) => request<MembershipLevelOptions>(`${base(slug, 'membership-levels')}/options`),
      create: (slug, payload) =>
        request<MembershipLevel>(base(slug, 'membership-levels'), { method: 'POST', body: payload }),
      update: (slug, id, payload, lease) =>
        request<MembershipLevel>(itemPath(slug, 'membership-levels', id), { method: 'PUT', body: payload }, lease),
    },
  }
}

export const nonprofitApi = createNonprofitApi()
