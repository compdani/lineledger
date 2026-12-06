import { clientFor } from '@/auth/clients'

/**
 * Staff recurring schedules.
 *
 * Recurring journal entries:
 *   GET/POST      /api/lineledger/companies/{slug}/recurring-journal-entries
 *   GET/PUT/DELETE /api/lineledger/companies/{slug}/recurring-journal-entries/{id}
 *   POST          .../{id}/generate | /pause | /resume
 *   GET           .../{id}/generated
 *
 * Recurring invoices and bills:
 *   GET/POST      /api/lineledger/companies/{slug}/recurring-documents/{kind}
 *   GET/PUT/DELETE .../{kind}/{id}
 *   POST          .../{kind}/{id}/generate | /pause | /resume
 *   GET           .../{kind}/{id}/generated
 *
 * Schedules store a line template and a calendar rule. The scheduled job turns
 * due schedules into drafts; the generated list and Generate now action drive
 * the same occurrence rules on demand. Every write on an existing schedule
 * sends the staff edit-lease token and version when the screen holds them.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export type RecurrenceFrequency = 'weekly' | 'monthly' | 'quarterly' | 'semi_annual' | 'annual'

export type RecurrenceDayAnchor = 'day_of_month' | 'last_day' | 'last_business_day'

export type RecurrenceEndType = 'never' | 'on_date' | 'after_occurrences'

export type RecurringDocumentKind = 'invoice' | 'bill'

export type RecurringAutomationMode = 'draft' | 'post' | 'post_and_email'

export interface RecurringScheduleInput {
  name: string
  frequency: RecurrenceFrequency
  day_anchor: RecurrenceDayAnchor
  day_of_month: number
  start_date: string
  end_type: RecurrenceEndType
  end_date: string
  max_occurrences: number
  /** Only sent on updates: false pauses the schedule, true resumes it. */
  is_active?: boolean
  /** Optimistic concurrency token from the loaded projection. */
  expected_updated?: string
}

export interface RecurringJournalLineInput {
  account_id: number
  debit_cents: number
  credit_cents: number
  memo: string
  contact_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface RecurringJournalInput extends RecurringScheduleInput {
  memo: string
  lines: RecurringJournalLineInput[]
  /** Create only: copy the lines of an active journal-entry template. */
  journal_entry_template_id?: number
}

export interface RecurringJournal extends RecurringJournalInput {
  id: string
  record_id: string
  next_run_date: string
  occurrences_generated: number
  last_generated_at: string
  paused_reason: string
  updated: string
}

export interface RecurringDocumentLineInput {
  account_id: number
  description: string
  quantity: string
  unit_price_cents: number
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface RecurringDocumentInput extends RecurringScheduleInput {
  memo: string
  contact_id: number
  new_contact_name?: string
  bill_type?: string
  vendor_reference?: string
  terms_id?: number
  automation_mode: RecurringAutomationMode
  lines: RecurringDocumentLineInput[]
}

export interface RecurringDocument extends RecurringDocumentInput {
  contact_name?: string
  id: string
  record_id: string
  document_type: RecurringDocumentKind
  next_run_date: string
  occurrences_generated: number
  last_generated_at: string
  paused_reason: string
  updated: string
}

/** Staff edit-lease credentials sent on writes to an existing schedule. */
export interface RecurringLease {
  token: string
  version: string
}

export interface RecurringGeneratedJournal {
  id: number
  entry_no: string
  entry_date: string
  status: 'draft' | 'posted' | 'voided'
}

export interface RecurringGeneratedDocument {
  id: number
  document_no: string
  document_date: string
  total_cents: number
  status: string
  path?: string
}

export interface RecurringGenerateResult {
  generated: {
    id: number
    document_type?: string
    period: string
    posted: boolean
  }
  schedule: RecurringJournal | RecurringDocument
}

export interface RecurringListResponse<T> {
  items: T[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface RecurringDocumentItemOption {
  id: number
  name: string
  sku: string
  description: string
  income_account_id: number
  expense_account_id: number
  default_price_cents: number
  default_tax_code_id: number
  default_secondary_tax_code_id: number
  is_active: boolean
}

export interface RecurringDocumentOptions {
  kind: RecurringDocumentKind
  contacts: Array<{
    id: number
    display_name: string
    is_customer: boolean
    is_vendor: boolean
    default_terms_id?: number
    default_tax_code_id?: number
  }>
  accounts: Array<{
    id: number
    code: string
    name: string
    type: string
    subtype: string
    default_tax_code_id: number
    is_active: boolean
  }>
  items: RecurringDocumentItemOption[]
  tax_codes: Array<{
    id: number
    code: string
    name: string
    rate: string
    applies_to: string
    is_recoverable: boolean
    is_active: boolean
  }>
  payment_terms: Array<{ id: number; name: string; days: number; is_active: boolean }>
}

export interface RecurringApi {
  documentOptions(slug: string, kind: RecurringDocumentKind, editingID?: string): Promise<RecurringDocumentOptions>
  listJournals(slug: string, page?: number): Promise<RecurringListResponse<RecurringJournal>>
  getJournal(slug: string, id: string): Promise<RecurringJournal>
  createJournal(slug: string, input: RecurringJournalInput): Promise<RecurringJournal>
  updateJournal(
    slug: string,
    id: string,
    input: RecurringJournalInput,
    lease?: RecurringLease,
  ): Promise<RecurringJournal>
  removeJournal(slug: string, id: string, lease?: RecurringLease): Promise<void>
  pauseJournal(slug: string, id: string, lease?: RecurringLease): Promise<RecurringJournal>
  resumeJournal(slug: string, id: string, lease?: RecurringLease): Promise<RecurringJournal>
  generateJournal(
    slug: string,
    id: string,
    lease?: RecurringLease,
  ): Promise<RecurringGenerateResult>
  listGeneratedJournal(
    slug: string,
    id: string,
  ): Promise<RecurringListResponse<RecurringGeneratedJournal>>
  listDocuments(
    slug: string,
    kind: RecurringDocumentKind,
  ): Promise<RecurringListResponse<RecurringDocument>>
  listAllDocuments(
    slug: string,
    filter?: { type?: string; page?: number },
  ): Promise<RecurringListResponse<RecurringDocument>>
  getDocument(slug: string, kind: RecurringDocumentKind, id: string): Promise<RecurringDocument>
  createDocument(
    slug: string,
    kind: RecurringDocumentKind,
    input: RecurringDocumentInput,
  ): Promise<RecurringDocument>
  updateDocument(
    slug: string,
    kind: RecurringDocumentKind,
    id: string,
    input: RecurringDocumentInput,
    lease?: RecurringLease,
  ): Promise<RecurringDocument>
  removeDocument(
    slug: string,
    kind: RecurringDocumentKind,
    id: string,
    lease?: RecurringLease,
  ): Promise<void>
  pauseDocument(
    slug: string,
    kind: RecurringDocumentKind,
    id: string,
    lease?: RecurringLease,
  ): Promise<RecurringDocument>
  resumeDocument(
    slug: string,
    kind: RecurringDocumentKind,
    id: string,
    lease?: RecurringLease,
  ): Promise<RecurringDocument>
  generateDocument(
    slug: string,
    kind: RecurringDocumentKind,
    id: string,
    lease?: RecurringLease,
  ): Promise<RecurringGenerateResult>
  listGeneratedDocuments(
    slug: string,
    kind: RecurringDocumentKind,
    id: string,
  ): Promise<RecurringListResponse<RecurringGeneratedDocument>>
}

export interface RecurringApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class RecurringApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'RecurringApiError'
    this.status = status
    this.payload = payload
  }
}

export function createRecurringApi(options: RecurringApiOptions = {}): RecurringApi {
  const baseURL = options.baseUrl ?? ''

  async function request<T>(
    path: string,
    method = 'GET',
    body?: unknown,
    lease?: RecurringLease,
  ): Promise<T> {
    const headers = new Headers({ Accept: 'application/json' })
    const token = options.token ? options.token() : clientFor('staff').authStore.token || null
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    if (body !== undefined) {
      headers.set('Content-Type', 'application/json')
    }
    if (lease?.token && lease.version) {
      headers.set('X-Edit-Lock-Token', lease.token)
      headers.set('X-Edit-Lock-Version', lease.version)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    const response = await fetchImpl(`${baseURL}${path}`, {
      method,
      headers,
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    })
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
      const row = payload && typeof payload === 'object' ? (payload as Record<string, unknown>) : {}
      throw new RecurringApiError(
        response.status,
        typeof row.message === 'string'
          ? row.message
          : `Recurring schedule request failed (${response.status}).`,
        payload,
      )
    }
    return payload as T
  }

  const journals = (slug: string) => `${companyBase(slug)}/recurring-journal-entries`
  const documents = (slug: string, kind: RecurringDocumentKind) =>
    `${companyBase(slug)}/recurring-documents/${kind}`

  return {
    listJournals(slug, page) {
      return request(page && page > 1 ? `${journals(slug)}?page=${page}` : journals(slug))
    },
    getJournal(slug, id) {
      return request(`${journals(slug)}/${encodeURIComponent(id)}`)
    },
    createJournal(slug, input) {
      return request(journals(slug), 'POST', input)
    },
    updateJournal(slug, id, input, lease) {
      return request(`${journals(slug)}/${encodeURIComponent(id)}`, 'PUT', input, lease)
    },
    async removeJournal(slug, id, lease) {
      await request(`${journals(slug)}/${encodeURIComponent(id)}`, 'DELETE', undefined, lease)
    },
    pauseJournal(slug, id, lease) {
      return request(`${journals(slug)}/${encodeURIComponent(id)}/pause`, 'POST', undefined, lease)
    },
    resumeJournal(slug, id, lease) {
      return request(`${journals(slug)}/${encodeURIComponent(id)}/resume`, 'POST', undefined, lease)
    },
    generateJournal(slug, id, lease) {
      return request(`${journals(slug)}/${encodeURIComponent(id)}/generate`, 'POST', undefined, lease)
    },
    listGeneratedJournal(slug, id) {
      return request(`${journals(slug)}/${encodeURIComponent(id)}/generated`)
    },
    listDocuments(slug, kind) {
      return request(documents(slug, kind))
    },
    documentOptions(slug, kind, editingID) {
      return request(
        `${companyBase(slug)}/recurring-documents/options?kind=${encodeURIComponent(kind)}${editingID ? `&editing_id=${encodeURIComponent(editingID)}` : ''}`,
      )
    },
    listAllDocuments(slug, filter = {}) {
      const query = new URLSearchParams()
      if (filter.type && filter.type !== 'all') query.set('type', filter.type)
      if (filter.page) query.set('page', String(filter.page))
      const path = `${companyBase(slug)}/recurring-documents`
      return request(query.size ? `${path}?${query}` : path)
    },
    getDocument(slug, kind, id) {
      return request(`${documents(slug, kind)}/${encodeURIComponent(id)}`)
    },
    createDocument(slug, kind, input) {
      return request(documents(slug, kind), 'POST', input)
    },
    updateDocument(slug, kind, id, input, lease) {
      return request(`${documents(slug, kind)}/${encodeURIComponent(id)}`, 'PUT', input, lease)
    },
    async removeDocument(slug, kind, id, lease) {
      await request(`${documents(slug, kind)}/${encodeURIComponent(id)}`, 'DELETE', undefined, lease)
    },
    pauseDocument(slug, kind, id, lease) {
      return request(`${documents(slug, kind)}/${encodeURIComponent(id)}/pause`, 'POST', undefined, lease)
    },
    resumeDocument(slug, kind, id, lease) {
      return request(`${documents(slug, kind)}/${encodeURIComponent(id)}/resume`, 'POST', undefined, lease)
    },
    generateDocument(slug, kind, id, lease) {
      return request(`${documents(slug, kind)}/${encodeURIComponent(id)}/generate`, 'POST', undefined, lease)
    },
    listGeneratedDocuments(slug, kind, id) {
      return request(`${documents(slug, kind)}/${encodeURIComponent(id)}/generated`)
    },
  }
}

export const recurringApi = createRecurringApi()
