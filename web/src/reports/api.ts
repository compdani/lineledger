import type { DepositReceiptOptions } from '@/banking/api'
import { listAll } from '@/listAll'
import { clientFor } from '@/auth/clients'

/**
 * Banking, fixed-asset, and financial-statement API: bank deposits, cheques,
 * the account register, the fixed asset register with monthly depreciation and
 * disposal, and the Profit & Loss and Balance Sheet statements.
 *
 * Every request uses the active staff PocketBase bearer token and mirrors the
 * routes registered in internal/web/banking_assets_reports.go. Amounts are
 * exact integer cents on the wire and in this module; display formatting never
 * performs floating point accounting.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export type DocumentStatus = 'draft' | 'posted' | 'voided' | (string & {})

export type DocumentAction = 'post' | 'void'

export type AssetStatus = 'active' | 'fully_depreciated' | 'disposed' | (string & {})

export interface DepositLineInput {
  account_id: number
  description: string
  /** Signed amounts are allowed on deposits for bank fees and adjustments. */
  amount_cents: number
  tax_cents?: number
}

export interface UndepositedSalesReceipt {
  id: number
  sales_receipt_no: string
  receipt_date: string
  contact_name: string
  payment_method: string
  amount_cents: number
}

export interface DepositSummary {
  id: number
  /** Native PocketBase id used by the staff edit lease. */
  record_id?: string
  deposit_no: string
  deposit_date: string
  amount_cents: number
  status: DocumentStatus
  memo: string
  updated: string
}

export interface DepositResult extends DepositSummary {
  bank_account_id: number
  journal_entry_id?: number
  lines: DepositLineInput[]
}

export interface DepositWritePayload {
  bank_account_id: number
  deposit_no?: string
  deposit_date: string
  memo?: string
  lines: (DepositLineInput | { sales_receipt_id: number } | { customer_receipt_id: number })[]
}

export interface DepositListResponse {
  items: DepositSummary[]
}

export interface ChequeLineInput {
  account_id: number
  description: string
  amount_cents: number
  tax_cents?: number
}

export interface ChequeSummary {
  id: number
  /** Native PocketBase id used by the staff edit lease. */
  record_id?: string
  cheque_no: string
  cheque_date: string
  payee_name: string
  amount_cents: number
  status: DocumentStatus
  memo: string
  updated: string
}

export interface ChequeResult extends ChequeSummary {
  bank_account_id: number
  payee_contact_id?: number
  journal_entry_id?: number
  lines: ChequeLineInput[]
}

export interface ChequeWritePayload {
  bank_account_id: number
  payee_contact_id?: number
  payee_name: string
  cheque_no?: string
  cheque_date: string
  memo?: string
  lines: ChequeLineInput[]
}

export interface ChequeListResponse {
  items: ChequeSummary[]
}

export interface TransferSummary {
  id: number
  record_id?: string
  transfer_no: string
  from_account_id: number
  to_account_id: number
  from_account_label?: string
  to_account_label?: string
  from_currency_code?: string
  to_currency_code?: string
  home_currency_code?: string
  has_home_amount_cents?: boolean
  home_amount_cents?: number
  journal_entry_id?: number
  transfer_date: string
  memo: string
  from_amount_cents: number
  to_amount_cents: number
  status: DocumentStatus
  updated: string
}

export interface TransferWritePayload {
  from_account_id: number
  to_account_id: number
  transfer_no?: string
  transfer_date: string
  from_amount_cents: number
  to_amount_cents: number
  memo?: string
}

export interface TransferListResponse {
  items: TransferSummary[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface AccountRegisterEntry {
  journal_entry_id: number
  entry_no: string
  entry_date: string
  memo: string
  source_kind: string
  source_public_id?: number
  debit_cents: number
  credit_cents: number
  running_balance_cents: number
  cleared?: boolean
  unsettled_void?: boolean
  account_amounts?: {
    signed_cents: number
    running_balance_cents: number
    missing: boolean
  }
}

export interface RegisterAccount {
  id: number
  code: string
  name: string
}

export interface AccountRegisterResult {
  account_id: number
  account_code: string
  account_name: string
  opening_balance_cents: number
  closing_balance_cents: number
  ledger_balance_cents?: number
  cleared_balance_cents?: number
  account_currency?: {
    code: string
    home_code: string
    opening_balance_cents: number
    closing_balance_cents: number
    ledger_balance_cents: number
    cleared_balance_cents: number
  }
  entries: AccountRegisterEntry[]
}

export interface AssetSummary {
  id: number
  /** Native PocketBase id used by the staff edit lease. */
  record_id?: string
  asset_no: string
  name: string
  description: string
  serial_number: string
  location: string
  acquired_date: string
  in_service_date: string
  cost_cents: number
  salvage_value_cents: number
  useful_life_months: number
  accumulated_depreciation_cents: number
  auto_depreciate: boolean
  status: AssetStatus
  disposed_at: string
  notes: string
  is_active: boolean
  updated: string
}

export type AssetSourceLineType = 'bill_line' | 'cheque_line' | 'journal_line'
export type AssetSourceType = 'bill' | 'cheque' | 'journal_entry'

export interface AssetSourcePrefill {
  source_type: AssetSourceType
  source_id: number
  name: string
  description: string
  asset_account_id: number
  acquired_date: string
  cost_cents: number
}

export interface AssetResult {
  source_type?: AssetSourceType
  source_id?: number
  id: number
  record_id?: string
  asset_no: string
  name: string
  description: string
  serial_number: string
  location: string
  acquired_date: string
  in_service_date: string
  asset_account_id: number
  accum_depreciation_account_id: number
  depreciation_expense_account_id: number
  cost_cents: number
  salvage_value_cents: number
  useful_life_months: number
  auto_depreciate: boolean
  accumulated_depreciation_cents: number
  status: AssetStatus
  disposed_at: string
  disposal_notes: string
  notes: string
  is_active: boolean
  asset_category_id?: number
  net_book_value_cents?: number
  updated: string
}

export interface AssetListResponse {
  items: AssetSummary[]
  meta?: {
    page: number
    per_page: number
    total: number
    total_pages: number
  }
}

export interface AssetListFilter {
  q?: string
  status?: string
  category?: number
  inactive?: boolean
  sort?: string
  dir?: 'asc' | 'desc'
  page?: number
  per_page?: number
}

export interface AssetCategory {
  id: number
  name: string
  description: string
  is_active: boolean
  asset_account_id: number
  accum_depreciation_account_id: number
  depreciation_expense_account_id: number
  default_useful_life_months: number
}

export interface AssetCategoryListResponse {
  items: AssetCategory[]
}

export interface DepreciationDraft {
  period: string
  entry_public_id: number
  entry_no: string
  entry_date: string
  entry_status: string
  amount_cents: number
  asset_count: number
}

export interface DepreciationDraftListResponse {
  items: DepreciationDraft[]
}

export interface AssetWritePayload {
  source_line_type?: AssetSourceLineType
  source_line_id?: number
  asset_no?: string
  name: string
  description?: string
  serial_number?: string
  location?: string
  asset_category_id?: number
  asset_account_id: number
  accum_depreciation_account_id?: number
  depreciation_expense_account_id?: number
  acquired_date: string
  in_service_date?: string
  cost_cents: number
  salvage_value_cents: number
  useful_life_months: number
  auto_depreciate?: boolean
  status?: string
  disposed_at?: string
  disposal_notes?: string
  notes?: string
  is_active?: boolean
}

export interface AssetDepreciationResult {
  asset: AssetResult
  period: string
  amount_cents: number
  journal_entry_id?: number
  already_posted: boolean
}

export interface AssetDisposalWritePayload {
  disposal_date: string
  proceeds_cents: number
  proceeds_account_id?: number
  gain_loss_account_id: number
  memo?: string
}

export interface AssetDisposalResult {
  asset: AssetResult
  gain_loss_cents: number
  journal_entry_id: number
}

export interface StatementLine {
  id: number
  code: string
  name: string
  type: string
  subtype: string
  balance_cents: number
}

export interface ProfitAndLossReport {
  from: string
  to: string
  income: StatementLine[]
  cost_of_goods_sold: StatementLine[]
  expenses: StatementLine[]
  total_income_cents: number
  total_cogs_cents: number
  gross_profit_cents: number
  total_expenses_cents: number
  net_income_cents: number
}

export interface BalanceSheetReport {
  as_of: string
  assets: StatementLine[]
  liabilities: StatementLine[]
  equity: StatementLine[]
  current_net_income_cents: number
  total_assets_cents: number
  total_liabilities_cents: number
  total_equity_cents: number
  balanced: boolean
}

type ActionLease = { token: string; version: string }

export interface ReportsApi {
  listDeposits(slug: string): Promise<DepositListResponse>
  listDepositReceipts?(slug: string): Promise<DepositReceiptOptions>
  listUndepositedSalesReceipts?(slug: string): Promise<{ items: UndepositedSalesReceipt[] }>
  createDeposit(slug: string, payload: DepositWritePayload): Promise<DepositResult>
  runDepositAction(slug: string, id: number, action: DocumentAction, lease?: ActionLease): Promise<DepositResult>
  listCheques(slug: string): Promise<ChequeListResponse>
  createCheque(slug: string, payload: ChequeWritePayload): Promise<ChequeResult>
  runChequeAction(slug: string, id: number, action: DocumentAction, lease?: ActionLease): Promise<ChequeResult>
  listTransfers(slug: string, filter?: { q?: string; page?: number; per_page?: number }): Promise<TransferListResponse>
  getTransfer(slug: string, id: number): Promise<TransferSummary>
  createTransfer(slug: string, payload: TransferWritePayload): Promise<TransferSummary>
  updateTransfer(slug: string, id: number, payload: TransferWritePayload, lease?: ActionLease): Promise<TransferSummary>
  runTransferAction(slug: string, id: number, action: DocumentAction, lease?: ActionLease): Promise<TransferSummary>
  deleteTransfer(slug: string, id: number): Promise<void>
  listRegisterAccounts(slug: string): Promise<{ items: RegisterAccount[] }>
  getAccountRegister(
    slug: string,
    accountId: number,
    from: string,
    to: string,
    source?: string,
  ): Promise<AccountRegisterResult>
  listAssets(slug: string, filter?: AssetListFilter): Promise<AssetListResponse>
  getAsset(slug: string, id: number): Promise<AssetResult>
  getAssetSourcePrefill(slug: string, type: AssetSourceLineType, id: number): Promise<AssetSourcePrefill>
  createAsset(slug: string, payload: AssetWritePayload): Promise<AssetResult>
  updateAsset(slug: string, id: number, payload: AssetWritePayload, lease?: ActionLease): Promise<AssetResult>
  changeAssetLifecycle(slug: string, id: number, action: 'archive' | 'restore' | 'delete'): Promise<void>
  listAssetCategories(slug: string): Promise<AssetCategoryListResponse>
  listDepreciationDrafts(slug: string): Promise<DepreciationDraftListResponse>
  depreciateAsset(slug: string, id: number, period: string, lease?: ActionLease): Promise<AssetDepreciationResult>
  disposeAsset(
    slug: string,
    id: number,
    payload: AssetDisposalWritePayload,
    lease?: ActionLease,
  ): Promise<AssetDisposalResult>
  getProfitAndLoss(slug: string, from: string, to: string): Promise<ProfitAndLossReport>
  getBalanceSheet(slug: string, asOf: string): Promise<BalanceSheetReport>
}

export interface ReportsApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class ReportsApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'ReportsApiError'
    this.status = status
    this.payload = payload
  }
}

export function createReportsApi(options: ReportsApiOptions = {}): ReportsApi {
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
      throw new ReportsApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new ReportsApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(path: string, method: string, body?: unknown, lease?: ActionLease): Promise<T> {
    return request<T>(path, {
      method,
      ...(body === undefined ? {} : { body: body as BodyInit }),
      ...(lease ? { headers: { 'X-Edit-Lock-Token': lease.token, 'X-Edit-Lock-Version': lease.version } } : {}),
    })
  }

  function documentPath(slug: string, segment: string, id?: number): string {
    const base = `${companyBase(slug)}/${segment}`
    return id === undefined ? base : `${base}/${encodeURIComponent(String(id))}`
  }

  function actionPath(slug: string, segment: string, id: number, action: DocumentAction): string {
    return `${documentPath(slug, segment, id)}/actions/${action}`
  }

  return {
    listDepositReceipts(slug) {
      return request(`${companyBase(slug)}/deposits/undeposited-receipts`)
    },
    listUndepositedSalesReceipts(slug) {
      return request(`${companyBase(slug)}/deposits/undeposited-sales-receipts`)
    },

    listDeposits(slug) {
      return request<DepositListResponse>(documentPath(slug, 'deposits'))
    },

    createDeposit(slug, payload) {
      return json<DepositResult>(documentPath(slug, 'deposits'), 'POST', payload)
    },

    runDepositAction(slug, id, action, lease) {
      return json<DepositResult>(actionPath(slug, 'deposits', id, action), 'POST', undefined, lease)
    },

    listCheques(slug) {
      return request<ChequeListResponse>(documentPath(slug, 'cheques'))
    },

    createCheque(slug, payload) {
      return json<ChequeResult>(documentPath(slug, 'cheques'), 'POST', payload)
    },

    runChequeAction(slug, id, action, lease) {
      return json<ChequeResult>(actionPath(slug, 'cheques', id, action), 'POST', undefined, lease)
    },

    listTransfers(slug) {
      return listAll<TransferListResponse>(request, documentPath(slug, 'transfers'))
    },

    getTransfer(slug, id) {
      return request<TransferSummary>(documentPath(slug, 'transfers', id))
    },

    createTransfer(slug, payload) {
      return json<TransferSummary>(documentPath(slug, 'transfers'), 'POST', payload)
    },

    updateTransfer(slug, id, payload, lease) {
      return json<TransferSummary>(documentPath(slug, 'transfers', id), 'PUT', payload, lease)
    },

    runTransferAction(slug, id, action, lease) {
      return json<TransferSummary>(actionPath(slug, 'transfers', id, action), 'POST', undefined, lease)
    },

    deleteTransfer(slug, id) {
      return request<void>(documentPath(slug, 'transfers', id), { method: 'DELETE' })
    },

    listRegisterAccounts(slug) {
      return request<{ items: RegisterAccount[] }>(documentPath(slug, 'banking/register/accounts'))
    },

    getAccountRegister(slug, accountId, from, to, source = '') {
      const query = new URLSearchParams({ from, to })
      if (source) {
        query.set('source', source)
      }
      return request<AccountRegisterResult>(
        `${documentPath(slug, 'accounts', accountId)}/register?${query.toString()}`,
      )
    },

    listAssets(slug, filter = {}) {
      const query = new URLSearchParams()
      if (filter.q) query.set('q', filter.q)
      if (filter.status) query.set('status', filter.status)
      if (filter.category) query.set('cat', String(filter.category))
      if (filter.inactive) query.set('inactive', '1')
      if (filter.sort) query.set('sort', filter.sort)
      if (filter.dir) query.set('dir', filter.dir)
      if (filter.page) query.set('page', String(filter.page))
      if (filter.per_page) query.set('per_page', String(filter.per_page))
      const path = documentPath(slug, 'assets')
      // A caller asking for a page gets exactly that page and its meta; the
      // forms and pickers still receive every row from the default call.
      if (!filter.page) {
        return listAll<AssetListResponse>(request, query.size ? `${path}?${query}` : path)
      }
      return request<AssetListResponse>(`${path}?${query}`)
    },

    getAsset(slug, id) {
      return request<AssetResult>(documentPath(slug, 'assets', id))
    },

    getAssetSourcePrefill(slug, type, id) {
      const query = new URLSearchParams({ source_type: type, source_id: String(id) })
      return request<AssetSourcePrefill>(`${documentPath(slug, 'assets/source-prefill')}?${query}`)
    },

    createAsset(slug, payload) {
      return json<AssetResult>(documentPath(slug, 'assets'), 'POST', payload)
    },

    updateAsset(slug, id, payload, lease) {
      return json<AssetResult>(documentPath(slug, 'assets', id), 'PUT', payload, lease)
    },

    changeAssetLifecycle(slug, id, action) {
      if (action === 'delete') return request<void>(documentPath(slug, 'assets', id), { method: 'DELETE' })
      return request<void>(`${documentPath(slug, 'assets', id)}/actions/${action}`, { method: 'POST' })
    },

    listAssetCategories(slug) {
      return request<AssetCategoryListResponse>(documentPath(slug, 'asset-categories'))
    },

    listDepreciationDrafts(slug) {
      return request<DepreciationDraftListResponse>(documentPath(slug, 'assets/depreciation-drafts'))
    },

    depreciateAsset(slug, id, period, lease) {
      return json<AssetDepreciationResult>(
        `${documentPath(slug, 'assets', id)}/actions/depreciate`,
        'POST',
        { period },
        lease,
      )
    },

    disposeAsset(slug, id, payload, lease) {
      return json<AssetDisposalResult>(
        `${documentPath(slug, 'assets', id)}/actions/dispose`,
        'POST',
        payload,
        lease,
      )
    },

    getProfitAndLoss(slug, from, to) {
      const query = new URLSearchParams({ from, to })
      return request<ProfitAndLossReport>(
        `${companyBase(slug)}/reports/profit-and-loss?${query.toString()}`,
      )
    },

    getBalanceSheet(slug, asOf) {
      const query = new URLSearchParams({ as_of: asOf })
      return request<BalanceSheetReport>(
        `${companyBase(slug)}/reports/balance-sheet?${query.toString()}`,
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
  return `Reports request failed (${status}).`
}

/** Default client bound to the same-origin staff session. */
export const reportsApi: ReportsApi = createReportsApi()
