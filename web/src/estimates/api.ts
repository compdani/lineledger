import { clientFor } from '@/auth/clients'

/**
 * Staff estimate (quote) API.
 *
 * Mirrors internal/web/estimates.go:
 *   GET    /api/lineledger/companies/{slug}/estimates
 *   GET    /api/lineledger/companies/{slug}/estimates/{id}
 *   POST   /api/lineledger/companies/{slug}/estimates
 *   PUT    /api/lineledger/companies/{slug}/estimates/{id}
 *   DELETE /api/lineledger/companies/{slug}/estimates/{id}
 *   POST   /api/lineledger/companies/{slug}/estimates/{id}/actions/{action}
 *
 * Estimates never post to the ledger. Conversion returns the draft invoice or
 * open sales order created by the existing document services.
 */

const API_PREFIX = '/api/lineledger/companies'

export type EstimateStatus = 'pending' | 'accepted' | 'rejected' | 'converted' | 'expired' | (string & {})
export type EstimateAction = 'accept' | 'reject' | 'convert' | 'convert-to-sales-order'

export interface EstimateLine {
  id: number
  account_id: number
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
  description: string
  service_date?: string
  quantity: string
  unit_price_cents: number
  line_discount_cents: number
  line_discount_pct?: string
  line_subtotal_cents: number
  line_tax_cents: number
  secondary_tax_cents: number
  line_total_cents: number
  line_order: number
}

export interface EstimateSummary {
  id: number
  /** Native record id used for the staff edit lease. */
  record_id?: string
  contact_id: number
  contact_name: string
  sales_rep_id?: number
  estimate_no: string
  estimate_date: string
  expires_on?: string
  terms_id?: number
  customer_po: string
  status: EstimateStatus
  effective_status: EstimateStatus
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  memo: string
  customer_message: string
  converted_invoice_id?: number
  converted_sales_order_id?: number
  updated: string
}

export interface EstimateDetail extends EstimateSummary {
  lines: EstimateLine[]
}

export interface EstimateLineInput {
  account_id: number
  description: string
  quantity: string
  unit_price_cents: number
  service_date?: string
  line_discount_cents?: number
  line_discount_pct?: string
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

export interface EstimateWritePayload {
  contact_id: number
  new_contact_name?: string
  estimate_no?: string
  estimate_date: string
  expires_on?: string
  customer_po?: string
  terms_id?: number
  sales_rep_id?: number
  memo?: string
  customer_message?: string
  lines: EstimateLineInput[]
}

export interface EstimateListResponse {
  items: EstimateSummary[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface EstimateListOptions {
  search?: string
  status?: string
  limit?: number
  page?: number
  per_page?: number
}

export interface EstimatesApi {
  listEstimates(slug: string, options?: EstimateListOptions): Promise<EstimateListResponse>
  getEstimate(slug: string, id: number): Promise<EstimateDetail>
  createEstimate(slug: string, payload: EstimateWritePayload): Promise<EstimateDetail>
  updateEstimate(slug: string, id: number, payload: EstimateWritePayload): Promise<EstimateDetail>
  deleteEstimate(slug: string, id: number): Promise<void>
  runEstimateAction(slug: string, id: number, action: EstimateAction): Promise<unknown>
}

export interface EstimatesApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class EstimatesApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'EstimatesApiError'
    this.status = status
    this.payload = payload
  }
}

export function createEstimatesApi(options: EstimatesApiOptions = {}): EstimatesApi {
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
      throw new EstimatesApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new EstimatesApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function base(slug: string): string {
    return `${API_PREFIX}/${encodeURIComponent(slug)}/estimates`
  }

  function one(slug: string, id: number): string {
    return `${base(slug)}/${encodeURIComponent(String(id))}`
  }

  return {
    listEstimates(slug, options = {}) {
      const params = new URLSearchParams()
      if (options.search?.trim()) {
        params.set('q', options.search.trim())
      }
      if (options.status && options.status !== 'all') {
        params.set('status', options.status)
      }
      if (options.limit) {
        params.set('limit', String(options.limit))
      }
      if (options.page) {
        params.set('page', String(options.page))
      }
      if (options.per_page) {
        params.set('per_page', String(options.per_page))
      }
      const query = params.toString()
      return request<EstimateListResponse>(`${base(slug)}${query ? `?${query}` : ''}`)
    },

    getEstimate(slug, id) {
      return request<EstimateDetail>(one(slug, id))
    },

    createEstimate(slug, payload) {
      return request<EstimateDetail>(base(slug), { method: 'POST', body: payload as unknown as BodyInit })
    },

    updateEstimate(slug, id, payload) {
      return request<EstimateDetail>(one(slug, id), { method: 'PUT', body: payload as unknown as BodyInit })
    },

    async deleteEstimate(slug, id) {
      await request<null>(one(slug, id), { method: 'DELETE' })
    },

    runEstimateAction(slug, id, action) {
      return request<unknown>(`${one(slug, id)}/actions/${action}`, { method: 'POST' })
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
  return `Estimate request failed (${status}).`
}

export const estimatesApi = createEstimatesApi()
