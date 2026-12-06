import { clientFor } from '@/auth/clients'

/**
 * Staff Bank Reconciliation API client.
 *
 * Mirrors the routes registered by internal/web/bank_reconciliation.go under
 * /api/lineledger/companies/{slug}/bank-reconciliations. Every monetary amount
 * is exact integer cents on the wire and in this module.
 */

const API_PREFIX = '/api/lineledger/companies'

function reconciliationsBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}/bank-reconciliations`
}

export type BankReconciliationStatus = 'in_progress' | 'completed' | (string & {})

export interface BankReconciliationAccountOption {
  id: number
  code: string
  name: string
  subtype: 'bank' | 'credit_card' | (string & {})
  currency_code: string
  foreign_currency?: string
}

export interface BankReconciliationPickerAccount {
  id: number
  code: string
  name: string
  type: string
  subtype: string
}

export interface BankReconciliationDefaults {
  statement_date: string
  beginning_balance_cents: number
  service_charge_account_id: number | null
  interest_earned_account_id: number | null
}

export interface BankReconciliationLine {
  id: number
  journal_entry_id: number
  entry_no: string
  entry_date: string
  memo: string
  payment_method?: string
  payment_method_kind?: 'cheque' | 'payment_method' | (string & {})
  amount_cents: number
  home_amount_cents: number
  amount_missing: boolean
  marked: boolean
}

export interface BankReconciliationSummary {
  id: number
  account_id: number
  account_code: string
  account_name: string
  account_subtype: string
  currency_code: string
  foreign_currency?: string
  company_currency_code: string
  statement_date: string
  beginning_balance_cents: number
  ending_balance_cents: number
  cleared_balance_cents: number
  difference_cents: number
  service_charge_cents: number
  service_charge_date?: string
  service_charge_account_id: number | null
  service_charge_account_code?: string
  service_charge_entry_id: number | null
  service_charge_entry_no?: string
  interest_earned_cents: number
  interest_earned_date?: string
  interest_earned_account_id: number | null
  interest_earned_account_code?: string
  interest_earned_entry_id: number | null
  interest_earned_entry_no?: string
  status: BankReconciliationStatus
  marked_line_ids: number[]
  completed_at?: string
  completed_by_name?: string
  can_undo: boolean
}

export interface BankReconciliationSession extends BankReconciliationSummary {
  payments: BankReconciliationLine[]
  deposits: BankReconciliationLine[]
  payments_marked_count: number
  payments_marked_cents: number
  deposits_marked_count: number
  deposits_marked_cents: number
  missing_amount_count: number
}

export interface BankReconciliationHistoryItem {
  id: number
  account_id: number
  statement_date: string
  beginning_balance_cents: number
  ending_balance_cents: number
  service_charge_cents: number
  interest_earned_cents: number
  status: BankReconciliationStatus
  completed_at?: string
  completed_by_name?: string
  can_undo: boolean
}

export interface BankReconciliationWorkspace {
  company_currency_code: string
  accounts: BankReconciliationAccountOption[]
  expense_accounts: BankReconciliationPickerAccount[]
  income_accounts: BankReconciliationPickerAccount[]
  selected_account_id: number | null
  selected_account: BankReconciliationAccountOption | null
  defaults: BankReconciliationDefaults | null
  current: BankReconciliationSession | null
  history: BankReconciliationHistoryItem[]
  latest_completed_id: number | null
}

export interface BankReconciliationDetail extends BankReconciliationSummary {
  deposits: BankReconciliationLine[]
  payments: BankReconciliationLine[]
  deposits_total_cents: number
  payments_total_cents: number
  deposits_count: number
  payments_count: number
  missing_amount_count: number
}

export interface BankReconciliationAdjustmentPayload {
  cents: number
  date?: string
  account_id: number
}

export interface BankReconciliationBeginPayload {
  account_id: number
  statement_date: string
  ending_balance_cents: number
  service_charge?: BankReconciliationAdjustmentPayload
  interest_earned?: BankReconciliationAdjustmentPayload
}

export interface BankReconciliationDetailsPayload {
  statement_date: string
  beginning_balance_cents: number
  ending_balance_cents: number
  service_charge?: BankReconciliationAdjustmentPayload
  interest_earned?: BankReconciliationAdjustmentPayload
}

export interface BankReconciliationStatementMetadata {
  filename: string
  read: boolean
  ending_balance_cents: number | null
  statement_date: string | null
  begin_date: string | null
  currency: string | null
}

export interface BankReconciliationDeleteResult {
  id: number
  was_completed: boolean
  service_charge_reversal_id?: number
  interest_earned_reversal_id?: number
}

export interface BankReconciliationApi {
  getWorkspace(slug: string, accountId?: number | null): Promise<BankReconciliationWorkspace>
  getDetail(slug: string, id: number): Promise<BankReconciliationDetail>
  begin(slug: string, payload: BankReconciliationBeginPayload): Promise<BankReconciliationSession>
  beginWithStatement(
    slug: string,
    payload: BankReconciliationBeginPayload,
    file: File,
  ): Promise<BankReconciliationSession>
  statementMetadata(slug: string, file: File): Promise<BankReconciliationStatementMetadata>
  updateDetails(
    slug: string,
    id: number,
    payload: BankReconciliationDetailsPayload,
  ): Promise<BankReconciliationSession>
  replaceMarkedLines(
    slug: string,
    id: number,
    markedLineIds: number[],
  ): Promise<BankReconciliationSession>
  toggleMark(slug: string, id: number, lineId: number): Promise<BankReconciliationSession>
  complete(slug: string, id: number): Promise<BankReconciliationDetail>
  cancel(slug: string, id: number): Promise<BankReconciliationDeleteResult>
  undo(slug: string, id: number): Promise<BankReconciliationDeleteResult>
}

export interface BankReconciliationApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class BankReconciliationApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'BankReconciliationApiError'
    this.status = status
    this.payload = payload
  }
}

export function createBankReconciliationApi(
  options: BankReconciliationApiOptions = {},
): BankReconciliationApi {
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
      throw new BankReconciliationApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new BankReconciliationApiError(
        response.status,
        errorMessage(payload, response.status),
        payload,
      )
    }
    return payload as T
  }

  function json<T>(path: string, method: string, body?: unknown): Promise<T> {
    return request<T>(path, {
      method,
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function itemPath(slug: string, id: number): string {
    return `${reconciliationsBase(slug)}/${encodeURIComponent(String(id))}`
  }

  return {
    getWorkspace(slug, accountId) {
      const base = reconciliationsBase(slug)
      if (accountId !== undefined && accountId !== null && accountId > 0) {
        const query = new URLSearchParams({ account_id: String(accountId) })
        return request<BankReconciliationWorkspace>(`${base}?${query.toString()}`)
      }
      return request<BankReconciliationWorkspace>(base)
    },

    getDetail(slug, id) {
      return request<BankReconciliationDetail>(itemPath(slug, id))
    },

    begin(slug, payload) {
      return json<BankReconciliationSession>(reconciliationsBase(slug), 'POST', payload)
    },

    beginWithStatement(slug, payload, file) {
      const body = new FormData()
      body.append('payload', JSON.stringify(payload))
      body.append('file', file)
      return request<BankReconciliationSession>(reconciliationsBase(slug), {
        method: 'POST',
        body,
      })
    },

    statementMetadata(slug, file) {
      const body = new FormData()
      body.append('file', file)
      return request<BankReconciliationStatementMetadata>(
        `${reconciliationsBase(slug)}/statement-metadata`,
        { method: 'POST', body },
      )
    },

    updateDetails(slug, id, payload) {
      return json<BankReconciliationSession>(`${itemPath(slug, id)}/details`, 'PUT', payload)
    },

    replaceMarkedLines(slug, id, markedLineIds) {
      return json<BankReconciliationSession>(`${itemPath(slug, id)}/marked-lines`, 'PUT', {
        marked_line_ids: markedLineIds,
      })
    },

    toggleMark(slug, id, lineId) {
      return json<BankReconciliationSession>(`${itemPath(slug, id)}/actions/toggle-mark`, 'POST', {
        line_id: lineId,
      })
    },

    complete(slug, id) {
      return json<BankReconciliationDetail>(`${itemPath(slug, id)}/actions/complete`, 'POST')
    },

    cancel(slug, id) {
      return json<BankReconciliationDeleteResult>(`${itemPath(slug, id)}/actions/cancel`, 'POST')
    },

    undo(slug, id) {
      return json<BankReconciliationDeleteResult>(`${itemPath(slug, id)}/actions/undo`, 'POST')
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
  return `Bank reconciliation request failed (${status}).`
}

/** Default client bound to the same-origin staff session. */
export const bankReconciliationApi: BankReconciliationApi = createBankReconciliationApi()
