import { clientFor } from '@/auth/clients'

/** Staff form-style and invoice-template APIs (web/src/views). */
const API_PREFIX = '/api/lineledger/companies'

export interface FormStyleRow {
  id: number
  record_id?: string
  name: string
  layout: 'classic' | 'airy' | string
  show_logo: boolean
  accent_color?: string
  footer_message?: string
  is_default: boolean
  is_active: boolean
  updated: string
}

export interface FormStylePayload {
  name: string
  layout: string
  show_logo: boolean
  accent_color?: string
  footer_message?: string
  is_default: boolean
  is_active: boolean
}

export interface InvoiceTemplateLinePayload {
  item_id?: number
  account_id?: number
  description: string
  quantity: string
  unit_price_cents: number
  line_discount_pct?: string
  line_markup_pct?: string
  tax_code_id?: number
  secondary_tax_code_id?: number
  class_id?: number
  location_id?: number
}

export interface InvoiceTemplatePayload {
  name: string
  is_active: boolean
  lines: InvoiceTemplateLinePayload[]
}

export interface InvoiceTemplateLineRow extends InvoiceTemplateLinePayload {
  id: number
  line_order: number
}

export interface InvoiceTemplateRow {
  id: number
  record_id?: string
  name: string
  is_active: boolean
  lines: InvoiceTemplateLineRow[]
  updated: string
}

export interface Lease {
  token: string
  version: string
}

export interface SalesTemplatesApi {
  listFormStyles(slug: string): Promise<{ items: FormStyleRow[] }>
  createFormStyle(slug: string, payload: FormStylePayload): Promise<FormStyleRow>
  updateFormStyle(slug: string, id: number, payload: FormStylePayload, lease?: Lease): Promise<FormStyleRow>
  listInvoiceTemplates(slug: string): Promise<{ items: InvoiceTemplateRow[] }>
  getInvoiceTemplate(slug: string, id: number): Promise<InvoiceTemplateRow>
  createInvoiceTemplate(slug: string, payload: InvoiceTemplatePayload): Promise<InvoiceTemplateRow>
  updateInvoiceTemplate(slug: string, id: number, payload: InvoiceTemplatePayload, lease?: Lease): Promise<InvoiceTemplateRow>
  deleteInvoiceTemplate(slug: string, id: number, lease?: Lease): Promise<void>
}

export interface SalesTemplatesApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class SalesTemplatesApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'SalesTemplatesApiError'
    this.status = status
    this.payload = payload
  }
}

export function createSalesTemplatesApi(options: SalesTemplatesApiOptions = {}): SalesTemplatesApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) return options.token()
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) headers.set('Authorization', `Bearer ${token}`)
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
      throw new SalesTemplatesApiError(0, 'network')
    }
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
      throw new SalesTemplatesApiError(response.status, message(payload, response.status), payload)
    }
    return (payload ?? {}) as T
  }

  function companyBase(slug: string): string {
    return `${API_PREFIX}/${encodeURIComponent(slug)}`
  }

  function write<T>(path: string, method: string, body: unknown, lease?: Lease): Promise<T> {
    return request<T>(path, {
      method,
      ...(lease ? { headers: { 'X-Edit-Lock-Token': lease.token, 'X-Edit-Lock-Version': lease.version } } : {}),
      body: body as BodyInit,
    })
  }

  return {
    listFormStyles(slug) {
      return request<{ items: FormStyleRow[] }>(`${companyBase(slug)}/form-styles`)
    },
    createFormStyle(slug, payload) {
      return write<FormStyleRow>(`${companyBase(slug)}/form-styles`, 'POST', payload)
    },
    updateFormStyle(slug, id, payload, lease) {
      return write<FormStyleRow>(`${companyBase(slug)}/form-styles/${encodeURIComponent(String(id))}`, 'PUT', payload, lease)
    },
    listInvoiceTemplates(slug) {
      return request<{ items: InvoiceTemplateRow[] }>(`${companyBase(slug)}/invoice-templates`)
    },
    getInvoiceTemplate(slug, id) {
      return request<InvoiceTemplateRow>(`${companyBase(slug)}/invoice-templates/${encodeURIComponent(String(id))}`)
    },
    createInvoiceTemplate(slug, payload) {
      return write<InvoiceTemplateRow>(`${companyBase(slug)}/invoice-templates`, 'POST', payload)
    },
    updateInvoiceTemplate(slug, id, payload, lease) {
      return write<InvoiceTemplateRow>(`${companyBase(slug)}/invoice-templates/${encodeURIComponent(String(id))}`, 'PUT', payload, lease)
    },
    async deleteInvoiceTemplate(slug, id, lease) {
      await request<null>(`${companyBase(slug)}/invoice-templates/${encodeURIComponent(String(id))}`, {
        method: 'DELETE',
        ...(lease ? { headers: { 'X-Edit-Lock-Token': lease.token, 'X-Edit-Lock-Version': lease.version } } : {}),
      })
    },
  }
}

function message(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object') {
    if ('errors' in payload) {
      const fields = (payload as { errors?: Record<string, string[]> }).errors ?? {}
      const text = Object.values(fields).flat().join(' ')
      if (text) return text
    }
    if ('message' in payload) {
      const text = (payload as { message?: unknown }).message
      if (typeof text === 'string' && text.trim()) return text
    }
  }
  return `The request failed (${status}).`
}

export const salesTemplatesApi = createSalesTemplatesApi()
