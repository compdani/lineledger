import { clientFor } from '@/auth/clients'

/**
 * Staff cheque and deposit editors.
 *
 * Mirrors internal/web/banking_documents.go:
 *   GET    /companies/{slug}/deposits
 *   GET    /companies/{slug}/deposits/{id}
 *   POST   /companies/{slug}/deposits
 *   PUT    /companies/{slug}/deposits/{id}
 *   DELETE /companies/{slug}/deposits/{id}
 *   POST   /companies/{slug}/deposits/{id}/actions/{post|void}
 *   GET    /companies/{slug}/deposits/undeposited-sales-receipts
 * and the matching /cheques routes. Amounts are integer cents on the wire.
 */

const API_PREFIX = '/api/lineledger/companies'

export type BankingStatus = 'draft' | 'posted' | 'voided' | (string & {})
export type BankingAction = 'post' | 'void'

export interface LeaseCredentials {
  token: string
  version: string
}

export interface ChequeLine {
  id: number
  account_id: number
  contact_id?: number
  description: string
  amount_cents: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  tax_override_cents?: number
  secondary_tax_override_cents?: number
  tax_cents: number
  secondary_tax_cents: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface ChequeSummary {
  id: number
  record_id: string
  cheque_no: string
  cheque_date: string
  bank_account_id: number
  bank_account_name: string
  payee_contact_id?: number
  payee_name: string
  amount_cents: number
  status: BankingStatus
  memo: string
  payee_line1?: string
  payee_line2?: string
  payee_city?: string
  payee_region?: string
  payee_postal_code?: string
  payee_country?: string
  updated: string
  type?: 'expense' | 'payroll' | (string & {})
  pay_run_id?: number
  pay_run_no?: string
}

export interface ChequeDetail extends ChequeSummary {
  journal_entry_id?: number
  lines: ChequeLine[]
}

export interface ChequeLineInput {
  new_contact_name?: string
  account_id: number
  contact_id?: number
  description: string
  amount_cents: number
  tax_code_id?: number
  tax_override_cents?: number
  secondary_tax_code_id?: number
  secondary_tax_override_cents?: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface ChequeWritePayload {
  post?: boolean
  bank_account_id: number
  cheque_no: string
  cheque_date: string
  payee_contact_id?: number
  payee_name: string
  new_payee_name?: string
  payee_address?: ChequeAddress
  update_payee_address?: boolean
  memo?: string
  lines: ChequeLineInput[]
}

export interface ChequeAddress {
  line1: string
  line2: string
  city: string
  region: string
  postal_code: string
  country: string
}

export interface DepositLine {
  id: number
  sales_receipt_id?: number
  sales_receipt_no?: string
  customer_receipt_id?: number
  receipt_no?: string
  account_id?: number
  contact_id?: number
  description: string
  amount_cents: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface DepositSummary {
  id: number
  record_id: string
  deposit_no: string
  deposit_date: string
  bank_account_id: number
  bank_account_name: string
  amount_cents: number
  status: BankingStatus
  memo: string
  updated: string
}

export interface DepositDetail extends DepositSummary {
  journal_entry_id?: number
  lines: DepositLine[]
}

export interface DepositReceiptLineInput {
  sales_receipt_id: number
}

export interface DepositCustomerReceiptLineInput {
  customer_receipt_id: number
}

export interface DepositAccountLineInput {
  account_id: number
  contact_id?: number
  description: string
  amount_cents: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface DepositWritePayload {
  post?: boolean
  bank_account_id: number
  deposit_no?: string
  deposit_date: string
  memo?: string
  lines: (DepositReceiptLineInput | DepositCustomerReceiptLineInput | DepositAccountLineInput)[]
}

export interface DepositReceiptOption {
  id: number
  source: 'customer' | 'sales'
  receipt_no: string
  receipt_date: string
  contact_name: string
  payment_method: string
  reference: string
  amount_cents: number
  included: boolean
}

export interface DepositReceiptOptions {
  items: DepositReceiptOption[]
  today: string
  company_currency_code: string
}

export interface UndepositedSalesReceipt {
  id: number
  sales_receipt_no: string
  receipt_date: string
  contact_name: string
  payment_method: string
  amount_cents: number
}

export interface BankingListResponse<T> {
  items: T[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export type DepositReceiptExportFormat = 'pdf' | 'csv' | 'xlsx'

export interface DepositReceiptExport {
  deposit_id?: number
  bank_account_id?: number
  date: string
  rows: { source: DepositReceiptOption['source']; id: number; selected: boolean }[]
}

export interface BankingApi {
  listCheques(slug: string, options?: { search?: string; status?: string; page?: number; per_page?: number }): Promise<BankingListResponse<ChequeSummary>>
  getChequeNumber(slug: string, bankAccountId: number, number: string, chequeId?: number, suggest?: boolean): Promise<{ next_cheque_no: string; duplicate: boolean }>
  getCheque(slug: string, id: number): Promise<ChequeDetail>
  createCheque(slug: string, payload: ChequeWritePayload): Promise<ChequeDetail>
  updateCheque(slug: string, id: number, payload: ChequeWritePayload, lease?: LeaseCredentials): Promise<ChequeDetail>
  deleteCheque(slug: string, id: number, lease?: LeaseCredentials): Promise<void>
  runChequeAction(slug: string, id: number, action: BankingAction, lease?: LeaseCredentials): Promise<ChequeDetail>
  listDeposits(slug: string, options?: { search?: string; status?: string; page?: number; per_page?: number }): Promise<BankingListResponse<DepositSummary>>
  getDeposit(slug: string, id: number): Promise<DepositDetail>
  createDeposit(slug: string, payload: DepositWritePayload): Promise<DepositDetail>
  updateDeposit(slug: string, id: number, payload: DepositWritePayload, lease?: LeaseCredentials): Promise<DepositDetail>
  deleteDeposit(slug: string, id: number, lease?: LeaseCredentials): Promise<void>
  runDepositAction(slug: string, id: number, action: BankingAction, lease?: LeaseCredentials): Promise<DepositDetail>
  exportDepositReceipts?(slug: string, format: DepositReceiptExportFormat, payload: DepositReceiptExport): Promise<{ blob: Blob; filename: string }>
  listDepositReceipts(slug: string, deposit?: number): Promise<DepositReceiptOptions>
  listUndepositedSalesReceipts(slug: string): Promise<BankingListResponse<UndepositedSalesReceipt>>
}

export interface BankingApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class BankingApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'BankingApiError'
    this.status = status
    this.payload = payload
  }
}

export function createBankingApi(options: BankingApiOptions = {}): BankingApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}, lease?: LeaseCredentials, download?: (response: Response) => Promise<T>): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    if (lease) {
      headers.set('X-Edit-Lock-Token', lease.token)
      headers.set('X-Edit-Lock-Version', lease.version)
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
      throw new BankingApiError(0, 'network')
    }
    if (download && response.ok) return download(response)
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new BankingApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function company(slug: string, segment: string): string {
    return `${API_PREFIX}/${encodeURIComponent(slug)}/${segment}`
  }

  function one(slug: string, segment: string, id: number): string {
    return `${company(slug, segment)}/${encodeURIComponent(String(id))}`
  }

  function listQuery(options: { search?: string; status?: string; page?: number; per_page?: number } = {}): string {
    const params = new URLSearchParams()
    if (options.search?.trim()) {
      params.set('search', options.search.trim())
    }
    if (options.status && options.status !== 'all') {
      params.set('status', options.status)
    }
    if (options.page) {
      params.set('page', String(options.page))
    }
    if (options.per_page) {
      params.set('per_page', String(options.per_page))
    }
    const query = params.toString()
    return query ? `?${query}` : ''
  }

  return {
    listCheques(slug, options = {}) {
      return request<BankingListResponse<ChequeSummary>>(`${company(slug, 'cheques')}${listQuery(options)}`)
    },
    getChequeNumber(slug, bankAccountId, number, chequeId, suggest) {
      const query = new URLSearchParams({ bank_account_id: String(bankAccountId), number })
      if (chequeId) query.set('cheque_id', String(chequeId))
      if (suggest) query.set('suggest', '1')
      return request<{ next_cheque_no: string; duplicate: boolean }>(`${company(slug, 'cheques')}/number?${query}`)
    },
    getCheque(slug, id) {
      return request<ChequeDetail>(one(slug, 'cheques', id))
    },
    createCheque(slug, payload) {
      return request<ChequeDetail>(company(slug, 'cheques'), { method: 'POST', body: payload as unknown as BodyInit })
    },
    updateCheque(slug, id, payload, lease) {
      return request<ChequeDetail>(one(slug, 'cheques', id), { method: 'PUT', body: payload as unknown as BodyInit }, lease)
    },
    async deleteCheque(slug, id, lease) {
      await request<null>(one(slug, 'cheques', id), { method: 'DELETE' }, lease)
    },
    runChequeAction(slug, id, action, lease) {
      return request<ChequeDetail>(`${one(slug, 'cheques', id)}/actions/${action}`, { method: 'POST' }, lease)
    },
    listDeposits(slug, options = {}) {
      return request<BankingListResponse<DepositSummary>>(`${company(slug, 'deposits')}${listQuery(options)}`)
    },
    getDeposit(slug, id) {
      return request<DepositDetail>(one(slug, 'deposits', id))
    },
    createDeposit(slug, payload) {
      return request<DepositDetail>(company(slug, 'deposits'), { method: 'POST', body: payload as unknown as BodyInit })
    },
    updateDeposit(slug, id, payload, lease) {
      return request<DepositDetail>(one(slug, 'deposits', id), { method: 'PUT', body: payload as unknown as BodyInit }, lease)
    },
    async deleteDeposit(slug, id, lease) {
      await request<null>(one(slug, 'deposits', id), { method: 'DELETE' }, lease)
    },
    runDepositAction(slug, id, action, lease) {
      return request<DepositDetail>(`${one(slug, 'deposits', id)}/actions/${action}`, { method: 'POST' }, lease)
    },
    exportDepositReceipts(slug, format, payload) {
      return request(`${company(slug, 'deposits/undeposited-receipts/export')}/${format}`,
        { method: 'POST', body: payload as unknown as BodyInit }, undefined, async (response) => ({
          blob: await response.blob(),
          filename: response.headers.get('Content-Disposition')?.match(/filename="([^"]+)"/)?.[1]
            ?? `undeposited-receipts.${format}`,
        }))
    },
    listDepositReceipts(slug, deposit) {
      const suffix = deposit ? `?deposit=${deposit}` : ''
      return request<DepositReceiptOptions>(`${company(slug, 'deposits/undeposited-receipts')}${suffix}`)
    },
    listUndepositedSalesReceipts(slug) {
      return request<BankingListResponse<UndepositedSalesReceipt>>(`${company(slug, 'deposits/undeposited-sales-receipts')}`)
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
  if (payload && typeof payload === 'object') {
    const row = payload as Record<string, unknown>
    const errors = row.errors
    if (errors && typeof errors === 'object') {
      for (const value of Object.values(errors as Record<string, unknown>)) {
        if (Array.isArray(value) && typeof value[0] === 'string') {
          return value[0]
        }
      }
    }
    if (typeof row.message === 'string' && row.message.trim()) {
      return row.message
    }
  }
  return `Banking request failed (${status}).`
}

export const bankingApi = createBankingApi()
