import { clientFor } from '@/auth/clients'
import { newIdempotencyKey } from '@/accounting/api'

/**
 * Staff pay-now expenses.
 *
 * Routes match internal/web/expenses.go. Amounts are integer cents.
 * Idempotency-Key is a header. Post and void send strict JSON and surface
 * data.confirmation_required on the 409 warning envelope.
 * GET /expenses/options is provided by a separate worker; expense_id keeps
 * inactive selections for that draft.
 */

const API_PREFIX = '/api/lineledger/companies'

export interface ExpenseAccountOption {
  id: number
  code: string
  name: string
  currency_code: string
  active: boolean
}

export interface ExpenseNamedOption {
  id: number
  name: string
  active: boolean
}

export interface ExpenseTaxCodeOption {
  id: number
  code: string
  name: string
  rate_percent: string
  is_recoverable: boolean
  active: boolean
}

export interface ExpenseOptions {
  payment_accounts: ExpenseAccountOption[]
  line_accounts: ExpenseAccountOption[]
  payment_methods: ExpenseNamedOption[]
  payees: (ExpenseNamedOption & {
    account_no?: string
    is_customer?: boolean
    is_vendor?: boolean
    is_employee?: boolean
    is_other_name?: boolean
  })[]
  tax_codes: ExpenseTaxCodeOption[]
  currency_code: string
  today: string
}

export interface ExpenseLineResult {
  id: number
  account_id: number
  description: string
  amount_cents: number
  tax_code_id?: number
  tax_cents: number
  tax_override_cents?: number
  secondary_tax_code_id?: number
  secondary_tax_cents: number
  secondary_tax_override_cents?: number
  line_total_cents: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_order: number
}

export interface ExpenseEditLockBanner {
  noun: string
  holder_name: string
  message: string
  can_take_over: boolean
  since_ms: number
  last_active_ms: number
}

/** Token and version the edit form holds. Show-page actions omit both. */
export interface ExpenseLockProof {
  token: string
  version: string
}

export interface ExpenseResult {
  id: number
  record_id?: string
  edit_lock?: ExpenseEditLockBanner
  payment_account_id: number
  payment_method_id?: number
  reference: string
  expense_date: string
  payee_contact_id?: number
  payee_name: string
  memo: string
  subtotal_cents: number
  tax_cents: number
  secondary_tax_cents: number
  amount_cents: number
  currency_code?: string
  fx_rate?: string
  home_amount_cents?: number
  status: 'draft' | 'posted' | 'void' | (string & {})
  posted_at?: string
  posted_by_user?: string
  voided_at?: string
  voided_by_user?: string
  journal_entry_id?: number
  journal_entry_no?: string
  reversal_journal_entry_id?: number
  reversal_journal_entry_no?: string
  lines: ExpenseLineResult[]
  updated: string
  replayed?: boolean
}

export interface ExpenseListFilter {
  search?: string
  status?: string
  payment_account_id?: number
  payment_method_id?: number
  payee_contact_id?: number
  from_date?: string
  to_date?: string
  limit?: number
  offset?: number
  page?: number
  per_page?: number
}

export interface ExpenseListResponse {
  items: ExpenseResult[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface ExpenseWriteLine {
  account_id: number
  description?: string
  amount_cents: number
  tax_code_id?: number
  tax_override_cents?: number
  secondary_tax_code_id?: number
  secondary_tax_override_cents?: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface ExpenseWritePayload {
  payment_account_id: number
  payment_method_id?: number
  reference?: string
  expense_date: string
  payee_contact_id?: number
  payee_name: string
  new_payee_name?: string
  memo?: string
  lines: ExpenseWriteLine[]
}

export interface ExpensePostPayload {
  confirm_warnings?: boolean
}

export interface ExpenseVoidPayload {
  void_date?: string
  memo?: string
  confirm_warnings?: boolean
}

export interface ExpensesApi {
  listExpenses(slug: string, filter?: ExpenseListFilter): Promise<ExpenseListResponse>
  getExpense(slug: string, id: number): Promise<ExpenseResult>
  getOptions(slug: string, expenseId?: number): Promise<ExpenseOptions>
  createExpense(slug: string, payload: ExpenseWritePayload, idempotencyKey?: string): Promise<ExpenseResult>
  updateExpense(
    slug: string,
    id: number,
    payload: ExpenseWritePayload,
    idempotencyKey?: string,
    lease?: ExpenseLockProof,
  ): Promise<ExpenseResult>
  deleteExpense(slug: string, id: number, idempotencyKey?: string, lease?: ExpenseLockProof): Promise<void>
  postExpense(
    slug: string,
    id: number,
    payload: ExpensePostPayload,
    idempotencyKey?: string,
    lease?: ExpenseLockProof,
  ): Promise<ExpenseResult>
  voidExpense(
    slug: string,
    id: number,
    payload: ExpenseVoidPayload,
    idempotencyKey?: string,
    lease?: ExpenseLockProof,
  ): Promise<ExpenseResult>
}

export interface ExpensesApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class ExpensesApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'ExpensesApiError'
    this.status = status
    this.payload = payload
  }
}

export interface ExpenseAttempt {
  signature: string
  key: string
}

/** Reuses the key when the logical action is unchanged, including a confirmation retry. */
export function sameExpenseAttempt(
  previous: ExpenseAttempt | null,
  signature: string,
  nextKey: () => string = newIdempotencyKey,
): ExpenseAttempt {
  if (previous?.signature === signature) {
    return previous
  }
  return { signature, key: nextKey() }
}

export function expenseConfirmationRequired(err: unknown): boolean {
  if (!(err instanceof ExpensesApiError) || err.status !== 409) {
    return false
  }
  const payload = err.payload
  if (!payload || typeof payload !== 'object' || !('data' in payload)) {
    return false
  }
  const data = (payload as { data?: unknown }).data
  return !!data && typeof data === 'object' && (data as { confirmation_required?: unknown }).confirmation_required === true
}

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/expenses`
}

export function createExpensesApi(options: ExpensesApiOptions = {}): ExpensesApi {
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
      throw new ExpensesApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new ExpensesApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(
    path: string,
    method: string,
    body: unknown,
    idempotencyKey?: string,
    lease?: ExpenseLockProof,
  ): Promise<T> {
    return request<T>(path, {
      method,
      headers: { ...idempotencyHeaders(idempotencyKey), ...leaseHeaders(lease) },
      body: body as BodyInit,
    })
  }

  return {
    listExpenses(slug, filter = {}) {
      return request<ExpenseListResponse>(listPath(slug, filter))
    },
    getExpense(slug, id) {
      return request<ExpenseResult>(`${companyBase(slug)}/${encodeURIComponent(String(id))}`)
    },
    getOptions(slug, expenseId) {
      const query = new URLSearchParams()
      if (expenseId !== undefined && Number.isSafeInteger(expenseId) && expenseId > 0) {
        query.set('expense_id', String(expenseId))
      }
      const suffix = query.toString()
      return request<ExpenseOptions>(`${companyBase(slug)}/options${suffix ? `?${suffix}` : ''}`)
    },
    createExpense(slug, payload, idempotencyKey) {
      return json<ExpenseResult>(companyBase(slug), 'POST', payload, idempotencyKey)
    },
    updateExpense(slug, id, payload, idempotencyKey, lease) {
      return json<ExpenseResult>(
        `${companyBase(slug)}/${encodeURIComponent(String(id))}`,
        'PUT',
        payload,
        idempotencyKey,
        lease,
      )
    },
    async deleteExpense(slug, id, idempotencyKey, lease) {
      await request<unknown>(`${companyBase(slug)}/${encodeURIComponent(String(id))}`, {
        method: 'DELETE',
        headers: { ...idempotencyHeaders(idempotencyKey), ...leaseHeaders(lease) },
      })
    },
    postExpense(slug, id, payload, idempotencyKey, lease) {
      return json<ExpenseResult>(
        `${companyBase(slug)}/${encodeURIComponent(String(id))}/actions/post`,
        'POST',
        payload,
        idempotencyKey,
        lease,
      )
    },
    voidExpense(slug, id, payload, idempotencyKey, lease) {
      return json<ExpenseResult>(
        `${companyBase(slug)}/${encodeURIComponent(String(id))}/actions/void`,
        'POST',
        payload,
        idempotencyKey,
        lease,
      )
    },
  }
}

function listPath(slug: string, filter: ExpenseListFilter): string {
  const query = new URLSearchParams()
  const search = filter.search?.trim()
  if (search) {
    query.set('search', search)
  }
  const status = filter.status?.trim()
  if (status) {
    query.set('status', status)
  }
  if (filter.from_date) {
    query.set('from_date', filter.from_date)
  }
  if (filter.to_date) {
    query.set('to_date', filter.to_date)
  }
  if (filter.payment_account_id) {
    query.set('payment_account_id', String(filter.payment_account_id))
  }
  if (filter.payment_method_id) {
    query.set('payment_method_id', String(filter.payment_method_id))
  }
  if (filter.payee_contact_id) {
    query.set('payee_contact_id', String(filter.payee_contact_id))
  }
  if (filter.limit !== undefined) {
    query.set('limit', String(filter.limit))
  }
  if (filter.offset !== undefined) {
    query.set('offset', String(filter.offset))
  }
  if (filter.page !== undefined) {
    query.set('page', String(filter.page))
  }
  if (filter.per_page !== undefined) {
    query.set('per_page', String(filter.per_page))
  }
  const suffix = query.toString()
  return `${companyBase(slug)}${suffix ? `?${suffix}` : ''}`
}

function idempotencyHeaders(key?: string): Record<string, string> {
  return { 'Idempotency-Key': key?.trim() ? key.trim() : newIdempotencyKey() }
}

function leaseHeaders(lease?: ExpenseLockProof): Record<string, string> {
  if (!lease?.token || !lease.version) {
    return {}
  }
  return {
    'X-Edit-Lock-Token': lease.token,
    'X-Edit-Lock-Version': lease.version,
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
  return `Expense request failed (${status}).`
}

export const expensesApi: ExpensesApi = createExpensesApi()
