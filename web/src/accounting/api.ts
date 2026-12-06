import { clientFor } from '@/auth/clients'

/**
 * Accounting workspace API: chart of accounts, manual journal entries, and the
 * trial balance report.
 *
 * Every request uses the active staff PocketBase bearer token and mirrors the
 * routes registered in internal/web/accounts.go, journal.go, journal_read.go,
 * and trial_balance.go. Amounts are always exact integer cents on the wire and
 * in this module; display formatting never performs floating point accounting.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export interface AccountSummary {
  id: number
  /** Native PocketBase id used by the staff edit lease. */
  record_id?: string
  parent_id: number
  code: string
  name: string
  type: string
  subtype: string
  normal_balance: string
  description: string
  active: boolean
  system: boolean
  balance_cents: number
  currency_code?: string
  default_tax_code_id?: number
  cash_flow_activity?: string
  use_in_transfers?: boolean
  use_for_expenses?: boolean
  has_activity?: boolean
  updated: string
}

export interface AccountListResponse {
  items: AccountSummary[]
  next_after: number | null
  multicurrency_enabled?: boolean
  currency_options?: string[]
  home_currency_code?: string
  today?: string
}

/**
 * POST/PUT .../accounts body. The public ID belongs in the path, never the
 * body; edits echo the loaded `updated` timestamp as `expected_updated`.
 */
export interface AccountSavePayload {
  expected_updated?: string
  code: string
  name: string
  subtype: string
  description: string
  parent_id: number
  active: boolean
  /** Zero clears the optional default tax code. */
  default_tax_code_id?: number
  currency_code?: string
  cash_flow_activity?: string
  use_in_transfers?: boolean
  use_for_expenses?: boolean
  opening_balance_cents?: number
  opening_balance_as_of?: string
}

export interface JournalSummary {
  id: number
  /** Native PocketBase id used by the staff edit lease. */
  record_id?: string
  entry_no: string
  date: string
  memo: string
  revision: number
  posted: boolean
  voided: boolean
  total_debit_cents?: number
}

export interface JournalLine {
  id: number
  account_id: number
  debit_cents: number
  credit_cents: number
  memo: string
  contact_id?: number
  new_contact_name?: string
  tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
  currency_code?: string
  fx_rate?: string
  foreign_debit_cents?: number
  foreign_credit_cents?: number
}

export interface JournalDetail extends JournalSummary {
  lines: JournalLine[]
  audit_trail?: {
    sequence: number
    action: string
    occurred_at: string
    actor: string
    actor_ip?: string
    payload: unknown
  }[]
}

export interface ListMeta {
  page: number
  per_page: number
  total: number
  total_pages: number
}

export interface JournalListResponse {
  items: JournalSummary[]
  meta?: ListMeta
  next_before?: number | null
}

export interface JournalLineInput {
  account_id: number
  debit_cents: number
  credit_cents: number
  memo: string
  contact_id?: number
  new_contact_name?: string
  tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
  currency_code?: string
  fx_rate?: string
  foreign_debit_cents?: number
  foreign_credit_cents?: number
}

export interface JournalWritePayload {
  date: string
  memo: string
  entry_no?: string
  lines: JournalLineInput[]
  confirm_warnings?: boolean
}

export interface JournalUpdatePayload extends JournalWritePayload {
  revision: number
}

export type JournalAction = 'post' | 'void' | 'reverse'

export interface JournalActionPayload {
  revision: number
  confirm_warnings?: boolean
  /** Optional reversal date; the server defaults to today. */
  date?: string
}

export interface JournalCommandResult {
  entry_id: number
  entry_no: string
  revision: number
  posted: boolean
  reversal_id: number
  replayed: boolean
}

export interface TrialBalanceAccount {
  id: number
  code: string
  name: string
  type: string
  debit_cents: number
  credit_cents: number
}

export interface TrialBalanceReport {
  as_of: string
  accounts: TrialBalanceAccount[]
  total_debit_cents: number
  total_credit_cents: number
}

export type TrialBalanceMode = 'fiscal' | 'cumulative'

export interface ListAccountsOptions {
  q?: string
  inactive?: boolean
}

export interface ListJournalsOptions {
  q?: string
  status?: string
  page?: number
  per_page?: number
}

export interface AccountingApi {
  listAccounts(slug: string, opts?: ListAccountsOptions): Promise<AccountListResponse>
  listAllAccounts(slug: string, opts?: ListAccountsOptions): Promise<AccountSummary[]>
  createAccount(slug: string, payload: AccountSavePayload): Promise<AccountSummary>
  updateAccount(slug: string, id: number, payload: AccountSavePayload): Promise<AccountSummary>
  mergeAccount(slug: string, id: number, targetId: number): Promise<{ survivor: AccountSummary; loser_id: number; moved: Record<string, number> }>
  listJournals(slug: string, opts?: ListJournalsOptions): Promise<JournalListResponse>
  getJournal(slug: string, id: number): Promise<JournalDetail>
  createJournal(
    slug: string,
    payload: JournalWritePayload,
    idempotencyKey?: string,
  ): Promise<JournalCommandResult>
  updateJournal(
    slug: string,
    id: number,
    payload: JournalUpdatePayload,
    idempotencyKey?: string,
  ): Promise<JournalCommandResult>
  runJournalAction(
    slug: string,
    id: number,
    action: JournalAction,
    payload: JournalActionPayload,
    idempotencyKey?: string,
  ): Promise<JournalCommandResult>
  getTrialBalance(
    slug: string,
    asOf: string,
    mode: TrialBalanceMode,
  ): Promise<TrialBalanceReport>
}

export interface AccountingApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class AccountingApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'AccountingApiError'
    this.status = status
    this.payload = payload
  }
}

/** Generates a fresh idempotency key for one journal command. */
export function newIdempotencyKey(): string {
  const generator = globalThis.crypto
  if (generator && typeof generator.randomUUID === 'function') {
    return generator.randomUUID()
  }
  return `accounting-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
}

/**
 * Formats exact integer cents for display, e.g. 123456 -> "1,234.56".
 * String-based so no floating point arithmetic touches the amount.
 */
export function formatCents(cents: number | bigint | string): string {
  let value: bigint
  if (typeof cents === 'number') {
    if (!Number.isSafeInteger(cents)) {
      return ''
    }
    value = BigInt(cents)
  } else {
    try {
      value = BigInt(cents)
    } catch {
      return ''
    }
  }
  const negative = value < 0n
  const digits = (negative ? -value : value).toString().padStart(3, '0')
  const whole = digits.slice(0, -2)
  const fraction = digits.slice(-2)
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  return `${negative ? '-' : ''}${grouped}.${fraction}`
}

/** Exact inverse of formatCents without grouping, e.g. 123456 -> "1234.56". */
export function centsToDecimalString(cents: number): string {
  if (!Number.isSafeInteger(cents)) {
    return ''
  }
  const negative = cents < 0
  const digits = String(Math.abs(cents)).padStart(3, '0')
  return `${negative ? '-' : ''}${digits.slice(0, -2)}.${digits.slice(-2)}`
}

const DECIMAL_INPUT = /^[+-]?(?:\d+(?:\.\d{0,2})?|\.\d{1,2})$/

/**
 * Parses a decimal money string to exact integer cents. Accepts an optional
 * sign, whole units, and at most two fractional digits. Returns null for any
 * other input (blank, thousands separators, more precision, or overflow).
 */
export function parseDecimalToCents(raw: string): number | null {
  const trimmed = raw.trim()
  if (!DECIMAL_INPUT.test(trimmed)) {
    return null
  }
  const negative = trimmed.startsWith('-')
  const body = trimmed.replace(/^[+-]/, '')
  if (body.replace('.', '').length > 16) {
    return null
  }
  const [wholePart, fractionPart = ''] = body.split('.')
  const whole = wholePart === '' ? '0' : wholePart
  const fraction = `${fractionPart}00`.slice(0, 2)
  let value = BigInt(whole) * 100n + BigInt(fraction)
  if (negative) {
    value = -value
  }
  if (value > BigInt(Number.MAX_SAFE_INTEGER) || value < BigInt(Number.MIN_SAFE_INTEGER)) {
    return null
  }
  return Number(value)
}

/** Local-calendar YYYY-MM-DD for date inputs and report defaults. */
export function todayDateString(): string {
  const now = new Date()
  const year = now.getFullYear()
  const month = String(now.getMonth() + 1).padStart(2, '0')
  const day = String(now.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

export function createAccountingApi(options: AccountingApiOptions = {}): AccountingApi {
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
      throw new AccountingApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new AccountingApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(path: string, method: string, body?: unknown, extraHeaders?: HeadersInit): Promise<T> {
    return request<T>(path, {
      method,
      headers: extraHeaders,
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function accountsPath(slug: string, opts: ListAccountsOptions = {}): string {
    const query = new URLSearchParams()
    if (opts.q) {
      query.set('q', opts.q)
    }
    if (opts.inactive) {
      query.set('inactive', '1')
    }
    const suffix = query.toString()
    return `${companyBase(slug)}/accounts${suffix ? `?${suffix}` : ''}`
  }

  function journalsPath(slug: string, opts: ListJournalsOptions = {}): string {
    const query = new URLSearchParams()
    if (opts.q) {
      query.set('q', opts.q)
    }
    if (opts.status) {
      query.set('status', opts.status)
    }
    if (opts.page !== undefined) {
      query.set('page', String(opts.page))
    }
    if (opts.per_page !== undefined) {
      query.set('per_page', String(opts.per_page))
    }
    const suffix = query.toString()
    return `${companyBase(slug)}/journal-entries${suffix ? `?${suffix}` : ''}`
  }

  function idempotencyHeaders(key?: string): HeadersInit {
    return { 'Idempotency-Key': key?.trim() ? key.trim() : newIdempotencyKey() }
  }

  return {
    listAccounts(slug, opts = {}) {
      return request<AccountListResponse>(accountsPath(slug, opts))
    },

    // Forms need inactive accounts too, to show a stored line; only the chart
    // page hides them.
    async listAllAccounts(slug, opts = {}) {
      const result = await request<AccountListResponse>(accountsPath(slug, { inactive: true, ...opts }))
      return result.items
    },

    createAccount(slug, payload) {
      return json<AccountSummary>(`${companyBase(slug)}/accounts`, 'POST', payload)
    },

    updateAccount(slug, id, payload) {
      return json<AccountSummary>(
        `${companyBase(slug)}/accounts/${encodeURIComponent(String(id))}`,
        'PUT',
        payload,
      )
    },

    mergeAccount(slug, id, targetId) {
      return json<{ survivor: AccountSummary; loser_id: number; moved: Record<string, number> }>(
        `${companyBase(slug)}/accounts/${encodeURIComponent(String(id))}/actions/merge`,
        'POST',
        { target_id: targetId },
      )
    },

    listJournals(slug, opts = {}) {
      return request<JournalListResponse>(journalsPath(slug, opts))
    },

    getJournal(slug, id) {
      return request<JournalDetail>(
        `${companyBase(slug)}/journal-entries/${encodeURIComponent(String(id))}`,
      )
    },

    createJournal(slug, payload, idempotencyKey) {
      return json<JournalCommandResult>(
        `${companyBase(slug)}/journal-entries`,
        'POST',
        payload,
        idempotencyHeaders(idempotencyKey),
      )
    },

    updateJournal(slug, id, payload, idempotencyKey) {
      return json<JournalCommandResult>(
        `${companyBase(slug)}/journal-entries/${encodeURIComponent(String(id))}`,
        'PATCH',
        payload,
        idempotencyHeaders(idempotencyKey),
      )
    },

    runJournalAction(slug, id, action, payload, idempotencyKey) {
      return json<JournalCommandResult>(
        `${companyBase(slug)}/journal-entries/${encodeURIComponent(String(id))}/actions/${action}`,
        'POST',
        payload,
        idempotencyHeaders(idempotencyKey),
      )
    },

    getTrialBalance(slug, asOf, mode) {
      const segment = mode === 'cumulative' ? 'ledger' : 'reports'
      const query = new URLSearchParams({ as_of: asOf })
      return request<TrialBalanceReport>(
        `${companyBase(slug)}/${segment}/trial-balance?${query.toString()}`,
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
  return `Accounting request failed (${status}).`
}

/** Default client bound to the same-origin staff session. */
export const accountingApi: AccountingApi = createAccountingApi()
