import { clientFor } from '@/auth/clients'

/**
 * Staff sales orders. Sales orders never post; fulfilment creates a draft
 * invoice and the effective status is open, partial, closed, or cancelled.
 *
 * Mirrors internal/web/sales_orders.go under /api/lineledger/companies/{slug}.
 */

const API_PREFIX = '/api/lineledger/companies'

export interface SalesOrderLine {
  id: number
  account_id: number
  item_id?: number
  description: string
  service_date?: string
  quantity: string
  qty_invoiced: string
  qty_backordered: string
  unit_price_cents: number
  line_discount_cents: number
  line_discount_pct: string
  tax_code_id?: number
  secondary_tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_subtotal_cents: number
  line_tax_cents: number
  secondary_tax_cents: number
  line_total_cents: number
}

export interface SalesOrderSummary {
  id: number
  record_id: string
  order_no: string
  contact_id: number
  contact_name: string
  order_date: string
  expected_date: string
  terms_id?: number
  terms_name?: string
  sales_rep_id?: number
  sales_rep_name?: string
  status: string
  stored_status: string
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  memo: string
  customer_message: string
  customer_po?: string
  ship_date?: string
  ship_via?: string
  fob?: string
  tracking_no?: string
  updated: string
}

export interface SalesOrderInvoice {
  id: number
  invoice_no: string
  invoice_date: string
  total_cents: number
  status: string
}

export interface SalesOrderDetail extends SalesOrderSummary {
  lines: SalesOrderLine[]
  invoices: SalesOrderInvoice[]
}

export interface SalesOrderLineInput {
  account_id: number
  description: string
  service_date?: string
  quantity: string
  unit_price_cents: number
  item_id?: number
  tax_code_id?: number
  secondary_tax_code_id?: number
  class_id?: number
  location_id?: number
  fund_id?: number
  line_discount_cents?: number
  line_discount_pct?: string
}

export interface SalesOrderWritePayload {
  contact_id: number
  new_contact_name?: string
  order_no?: string
  order_date: string
  expected_date?: string
  terms_id?: number
  sales_rep_id?: number
  memo?: string
  customer_message?: string
  customer_po?: string
  ship_date?: string
  ship_via?: string
  fob?: string
  tracking_no?: string
  lines: SalesOrderLineInput[]
}

export interface SalesOrderListResponse {
  items: SalesOrderSummary[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface SalesOrderListOptions {
  search?: string
  status?: string
  page?: number
  per_page?: number
}

export interface FulfillmentLine {
  line_id: number
  quantity: string
}

export interface LeaseCredentials {
  token: string
  version: string
}

export interface SalesOrdersApi {
  listSalesOrders(slug: string, options?: SalesOrderListOptions): Promise<SalesOrderListResponse>
  getSalesOrder(slug: string, id: number): Promise<SalesOrderDetail>
  createSalesOrder(slug: string, payload: SalesOrderWritePayload): Promise<SalesOrderDetail>
  updateSalesOrder(slug: string, id: number, payload: SalesOrderWritePayload, lease?: LeaseCredentials): Promise<SalesOrderDetail>
  deleteSalesOrder(slug: string, id: number, lease?: LeaseCredentials): Promise<void>
  fulfillSalesOrder(slug: string, id: number, lines: FulfillmentLine[], lease?: LeaseCredentials): Promise<SalesOrderDetail>
  cancelSalesOrder(slug: string, id: number, lease?: LeaseCredentials): Promise<SalesOrderDetail>
}

export interface SalesOrdersApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class SalesOrdersApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'SalesOrdersApiError'
    this.status = status
    this.payload = payload
  }
}

export function createSalesOrdersApi(options: SalesOrdersApiOptions = {}): SalesOrdersApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}, lease?: LeaseCredentials): Promise<T> {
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
      throw new SalesOrdersApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new SalesOrdersApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function base(slug: string): string {
    return `${API_PREFIX}/${encodeURIComponent(slug)}/sales-orders`
  }

  function one(slug: string, id: number): string {
    return `${base(slug)}/${encodeURIComponent(String(id))}`
  }

  return {
    listSalesOrders(slug, options = {}) {
      const params = new URLSearchParams()
      if (options.search?.trim()) {
        params.set('q', options.search.trim())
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
      if (options.page) {
        params.set('page', String(options.page))
      }
      if (options.per_page) {
        params.set('per_page', String(options.per_page))
      }
      const query = params.toString()
      return request<SalesOrderListResponse>(`${base(slug)}${query ? `?${query}` : ''}`)
    },
    getSalesOrder(slug, id) {
      return request<SalesOrderDetail>(one(slug, id))
    },
    createSalesOrder(slug, payload) {
      return request<SalesOrderDetail>(base(slug), { method: 'POST', body: payload as unknown as BodyInit })
    },
    updateSalesOrder(slug, id, payload, lease) {
      return request<SalesOrderDetail>(one(slug, id), { method: 'PUT', body: payload as unknown as BodyInit }, lease)
    },
    async deleteSalesOrder(slug, id, lease) {
      await request<null>(one(slug, id), { method: 'DELETE' }, lease)
    },
    fulfillSalesOrder(slug, id, lines, lease) {
      return request<SalesOrderDetail>(`${one(slug, id)}/fulfill`, { method: 'POST', body: { lines } as unknown as BodyInit }, lease)
    },
    cancelSalesOrder(slug, id, lease) {
      return request<SalesOrderDetail>(`${one(slug, id)}/cancel`, { method: 'POST' }, lease)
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
  return `Sales order request failed (${status}).`
}

export const salesOrdersApi = createSalesOrdersApi()
