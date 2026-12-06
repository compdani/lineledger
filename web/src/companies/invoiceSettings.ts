import { clientFor } from '@/auth/clients'
import { CompanyApiError, type SaveLease } from './api'

/**
 * Laravel's settings.invoices screen. Settings is stored in
 * companies.settings.invoice_settings; the tax number lives on the company.
 *
 * GET /api/lineledger/companies/{slug}/invoice-settings
 * PUT /api/lineledger/companies/{slug}/invoice-settings
 */

const API_PREFIX = '/api/lineledger'

export interface InvoiceSalesAccount {
  id: number
  code: string
  name: string
}

export interface InvoiceSettings {
  company_id: string
  updated: string
  can_edit: boolean
  default_sales_account_id: number | null
  show_logo: boolean
  show_company_info: boolean
  show_company_name: boolean
  show_legal_name: boolean
  show_company_address: boolean
  show_company_phone: boolean
  show_company_email: boolean
  show_company_website: boolean
  show_tax_number: boolean
  show_item_column: boolean
  show_qty_column: boolean
  show_tax_column: boolean
  show_terms: boolean
  show_template: boolean
  show_sales_rep: boolean
  show_customer_po: boolean
  show_ship_date: boolean
  show_ship_via: boolean
  show_fob: boolean
  show_tracking_no: boolean
  show_memo: boolean
  show_customer_message: boolean
  show_service_date_column: boolean
  hide_zero_qty_lines: boolean
  show_account_column: boolean
  show_unit_column: boolean
  show_discount_column: boolean
  show_markup_column: boolean
  show_class_column: boolean
  show_location_column: boolean
  show_document_discount: boolean
  show_payment_schedule: boolean
  email_cc_self: boolean
  footer_message: string
  email_from_address: string
  email_from_name: string
  email_default_message: string
  payment_instructions: string
  tax_number: string
  statement_columns?: Record<string, string[]>
  sales_accounts: InvoiceSalesAccount[]
}

export type UpdateInvoiceSettingsPayload = Partial<
  Omit<InvoiceSettings, 'company_id' | 'updated' | 'can_edit' | 'sales_accounts'>
> & { expected_updated?: string }

export interface InvoiceSettingsApi {
  get(slug: string): Promise<InvoiceSettings>
  /** Field visibility and statement columns, for the customer pages. */
  forDocuments(slug: string): Promise<Partial<InvoiceSettings>>
  update(slug: string, payload: UpdateInvoiceSettingsPayload, lease?: SaveLease): Promise<InvoiceSettings>
}

export interface InvoiceSettingsApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

function settingsPath(slug: string): string {
  return `${API_PREFIX}/companies/${encodeURIComponent(slug)}/invoice-settings`
}

export function createInvoiceSettingsApi(options: InvoiceSettingsApiOptions = {}): InvoiceSettingsApi {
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
      throw new CompanyApiError(0, 'network')
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new CompanyApiError(
        response.status,
        errorMessage(payload, response.status),
        payload,
        fieldErrors(payload),
      )
    }
    return payload as T
  }

  return {
    get(slug) {
      return request<InvoiceSettings>(settingsPath(slug))
    },
    forDocuments(slug) {
      return request<Partial<InvoiceSettings>>(`${API_PREFIX}/companies/${encodeURIComponent(slug)}/customer-document-settings`)
    },
    update(slug, payload, lease) {
      const headers: Record<string, string> = {}
      if (lease) {
        headers['X-Edit-Lock-Token'] = lease.token
        headers['X-Edit-Lock-Version'] = lease.version
      }
      return request<InvoiceSettings>(settingsPath(slug), {
        method: 'PUT',
        headers,
        body: payload as unknown as BodyInit,
      })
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
  return `Invoice settings request failed (${status}).`
}

function fieldErrors(payload: unknown): Record<string, string[]> {
  if (!payload || typeof payload !== 'object' || !('errors' in payload)) {
    return {}
  }
  const raw = (payload as { errors?: unknown }).errors
  if (!raw || typeof raw !== 'object') {
    return {}
  }
  const fields: Record<string, string[]> = {}
  for (const [key, value] of Object.entries(raw)) {
    if (Array.isArray(value)) {
      fields[key] = value.filter((item): item is string => typeof item === 'string')
    } else if (typeof value === 'string') {
      fields[key] = [value]
    }
  }
  return fields
}

export const invoiceSettingsApi: InvoiceSettingsApi = createInvoiceSettingsApi()
