import { clientFor } from '@/auth/clients'

/**
 * Contacts directory API: the shared customer, vendor, and employee list.
 *
 * Every request uses the active staff PocketBase bearer token and mirrors the
 * routes registered in internal/web/contacts.go. Public numeric IDs travel in
 * the path; updates echo the loaded `updated` timestamp as `expected_updated`.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export type ContactRole = 'customer' | 'vendor' | 'employee'

export interface ContactRecord {
  id: number
  /** Native PocketBase id used by the staff edit lease. */
  record_id?: string
  display_name: string
  company_name: string
  first_name: string
  last_name: string
  job_title?: string
  email: string
  phone: string
  mobile?: string
  account_no?: string
  tax_number: string
  default_terms_id?: number
  default_tax_code_id?: number
  preferred_payment_method_id?: number
  default_expense_account_id?: number
  credit_limit_cents?: number
  locale?: string
  parent_id?: number
  parent_name?: string
  invoice_emails_enabled?: boolean
  reminder_emails_enabled?: boolean
  is_customer: boolean
  is_vendor: boolean
  track_1099?: boolean
  is_employee: boolean
  is_other_name?: boolean
  billing_line1: string
  billing_line2: string
  billing_city: string
  billing_region: string
  billing_postal_code: string
  billing_country: string
  shipping_line1: string
  shipping_line2: string
  shipping_city: string
  shipping_region: string
  shipping_postal_code: string
  shipping_country: string
  notes: string
  active: boolean
  currency_code?: string
  ar_balance_cents?: number
  ap_balance_cents?: number
  created: string
  updated: string
}

export interface ContactListResponse {
  items: ContactRecord[]
  next_after?: number | null
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

/**
 * POST/PUT .../contacts body. The public ID belongs in the path, never the
 * body; edits add `expected_updated` from ContactRecord.updated.
 */
export interface ContactSavePayload {
  display_name: string
  company_name: string
  first_name: string
  last_name: string
  job_title?: string
  email: string
  phone: string
  mobile?: string
  account_no?: string
  tax_number: string
  default_terms_id?: number
  default_tax_code_id?: number
  preferred_payment_method_id?: number
  default_expense_account_id?: number
  credit_limit_cents?: number
  locale?: string
  parent_id?: number
  invoice_emails_enabled?: boolean
  reminder_emails_enabled?: boolean
  is_customer: boolean
  is_vendor: boolean
  track_1099?: boolean
  is_employee: boolean
  billing_line1: string
  billing_line2: string
  billing_city: string
  billing_region: string
  billing_postal_code: string
  billing_country: string
  shipping_line1: string
  shipping_line2: string
  shipping_city: string
  shipping_region: string
  shipping_postal_code: string
  shipping_country: string
  notes: string
  active: boolean
  /**
   * Omitted preserves the stored contact currency. An empty string or the
   * company home currency resets it. A foreign code must be enabled.
   */
  currency_code?: string
  /** Create only: the customer's opening receivable, posted as an opening invoice. */
  opening_balance_cents?: number
  opening_balance_date?: string
}

export interface ContactUpdatePayload extends ContactSavePayload {
  expected_updated: string
}

export interface ContactMergeResult {
  source_id: number
  target: ContactRecord
  moved_references: Record<string, number>
}

export interface ListContactsOptions {
  limit?: number
  after?: number
  role?: ContactRole
  active?: boolean
  q?: string
  page?: number
  per_page?: number
  sort?: 'name' | 'open_balance'
  dir?: 'asc' | 'desc'
}

export interface ContactsApi {
  listContacts(slug: string, opts?: ListContactsOptions): Promise<ContactListResponse>
  getContact(slug: string, id: number): Promise<ContactRecord>
  createContact(slug: string, payload: ContactSavePayload): Promise<ContactRecord>
  updateContact(slug: string, id: number, payload: ContactUpdatePayload): Promise<ContactRecord>
  mergeContact(slug: string, sourceId: number, targetId: number): Promise<ContactMergeResult>
}

export interface ContactsApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class ContactsApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'ContactsApiError'
    this.status = status
    this.payload = payload
  }
}

export function createContactsApi(options: ContactsApiOptions = {}): ContactsApi {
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
    if (body !== undefined && body !== null && !(body instanceof FormData)) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }

    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new ContactsApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new ContactsApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(
    path: string,
    method: string,
    body?: unknown,
    extraHeaders?: HeadersInit,
  ): Promise<T> {
    return request<T>(path, {
      method,
      headers: extraHeaders,
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function contactsPath(slug: string, opts: ListContactsOptions = {}): string {
    const query = new URLSearchParams()
    if (opts.limit !== undefined) {
      query.set('limit', String(opts.limit))
    }
    if (opts.after !== undefined) {
      query.set('after', String(opts.after))
    }
    if (opts.role) {
      query.set('role', opts.role)
    }
    if (opts.active !== undefined) {
      query.set('active', String(opts.active))
    }
    if (opts.q && opts.q.trim()) {
      query.set('q', opts.q.trim())
    }
    if (opts.page !== undefined) {
      query.set('page', String(opts.page))
    }
    if (opts.per_page !== undefined) {
      query.set('per_page', String(opts.per_page))
    }
    if (opts.sort) {
      query.set('sort', opts.sort)
    }
    if (opts.dir) {
      query.set('dir', opts.dir)
    }
    const suffix = query.toString()
    return `${companyBase(slug)}/contacts${suffix ? `?${suffix}` : ''}`
  }

  function contactPath(slug: string, id: number): string {
    return `${companyBase(slug)}/contacts/${encodeURIComponent(String(id))}`
  }

  return {
    listContacts(slug, opts = {}) {
      return request<ContactListResponse>(contactsPath(slug, opts))
    },

    getContact(slug, id) {
      return request<ContactRecord>(contactPath(slug, id))
    },

    createContact(slug, payload) {
      return json<ContactRecord>(`${companyBase(slug)}/contacts`, 'POST', payload)
    },

    updateContact(slug, id, payload) {
      return json<ContactRecord>(contactPath(slug, id), 'PUT', payload)
    },

    mergeContact(slug, sourceId, targetId) {
      return json<ContactMergeResult>(
        `${contactPath(slug, sourceId)}/actions/merge`,
        'POST',
        { target_id: targetId },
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
  if (typeof payload === 'string' && payload.trim()) {
    return payload
  }
  return `Contacts request failed (${status}).`
}

/**
 * Walks the contact cursor until `next_after` is empty. The server refuses a
 * `limit` above 100, so every list or picker that needs the whole directory
 * must request legal pages and follow the cursor instead of asking for one
 * oversized page. Laravel's page lists use 25-row windows; pickers load all.
 */
export async function listAllContacts(
  api: Pick<ContactsApi, 'listContacts'>,
  slug: string,
  options: Omit<ListContactsOptions, 'limit' | 'after'> = {},
  maxPages = 200,
): Promise<ContactRecord[]> {
  const items: ContactRecord[] = []
  const seen = new Set<number>()
  let after: number | undefined
  for (let page = 0; page < maxPages; page += 1) {
    const result = await api.listContacts(slug, {
      ...options,
      limit: 100,
      ...(after === undefined ? {} : { after }),
    })
    for (const contact of result.items) {
      if (!seen.has(contact.id)) {
        seen.add(contact.id)
        items.push(contact)
      }
    }
    const next = result.next_after
    if (next === null || next === undefined || next === after) {
      break
    }
    after = next
  }
  return items
}

/** Default client bound to the same-origin staff session. */
export const contactsApi: ContactsApi = createContactsApi()
