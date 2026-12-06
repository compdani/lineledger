import { clientFor } from '@/auth/clients'
import type { FolderFile } from './foldersApi'

/**
 * Document inbox.
 *
 * Mirrors internal/web/inbox.go:
 *   GET  /companies/{slug}/inbox
 *   POST /companies/{slug}/inbox
 *   GET  /companies/{slug}/inbox/{id}
 *   POST /companies/{slug}/inbox/{id}/dismiss
 *   POST /companies/{slug}/inbox/{id}/promote
 */

const API_PREFIX = '/api/lineledger/companies'

export interface ExtractedTax {
  label?: string
  rate_bp?: number
  amount_cents?: number
  tax_code_id?: number
}

export interface Extraction {
  vendor?: string
  subtotal_cents?: number
  amount_cents?: number
  currency?: string
  date?: string
  taxes?: ExtractedTax[]
  line_items?: Array<{ description?: string; amount_cents?: number }>
  suggested_account_id?: number
  suggested_account_reason?: string
}

export interface InboxItem {
  id: number
  source: 'upload' | 'email' | string
  status: string
  original_filename: string
  mime: string
  sender_email?: string
  extracted: Extraction
  suggested_contact_id?: number
  suggested_contact_name?: string
  suggested_document_type?: string
  promoted_document_type?: string
  promoted_document_id?: number
  ocr_error?: string
  created: string
  updated: string
  attachment?: FolderFile
}

export interface ContactOption {
  id: number
  display_name: string
  is_customer: boolean
  is_vendor: boolean
  is_employee: boolean
}

export interface AccountOption {
  id: number
  code: string
  name: string
  type: string
  subtype: string
  active: boolean
  use_for_expenses: boolean
}

export interface TaxCodeOption {
  id: number
  code: string
  name: string
  rate: string
  rate_bp: number
}

export interface BankLineOption {
  id: number
  account_id: number
  account_code: string
  account_name: string
  txn_date: string
  amount_cents: number
  description: string
}

export interface ReviewLine {
  account_id: number | null
  description: string
  amount_cents: number
  tax_code_id: number | null
  secondary_tax_code_id: number | null
  tax_override_cents: number | null
  secondary_tax_override_cents: number | null
}

export interface InboxDetail {
  item: InboxItem
  company_ocr_enabled: boolean
  operator_ocr_enabled: boolean
  ocr_available: boolean
  options: {
    contacts: ContactOption[]
    accounts: AccountOption[]
    payment_accounts: AccountOption[]
    tax_codes: TaxCodeOption[]
    bank_lines: BankLineOption[]
  }
  defaults: {
    document_type: string
    vendor: string
    date: string
    contact_id?: number
    lines: ReviewLine[]
    category_reason?: string
  }
}

export interface PromotionLine {
  account_id: number
  description: string
  amount_cents: number
  tax_code_id?: number | null
  secondary_tax_code_id?: number | null
  tax_override_cents?: number | null
  secondary_tax_override_cents?: number | null
}

export interface PromotionPayload {
  document_type: string
  vendor: string
  date: string
  contact_id?: number | null
  payment_account_id?: number | null
  bank_line_id?: number | null
  lines: PromotionLine[]
}

export interface PromotionResult {
  document_type: string
  document_id: number
  replayed?: boolean
  bank_match?: { journal_entry_id: number }
}

export interface InboxApi {
  list(slug: string): Promise<InboxItem[]>
  upload(slug: string, files: File[]): Promise<InboxItem[]>
  get(slug: string, id: number): Promise<InboxDetail>
  dismiss(slug: string, id: number): Promise<InboxItem>
  promote(slug: string, id: number, payload: PromotionPayload): Promise<PromotionResult>
}

export class InboxApiError extends Error {
  status: number
  field?: string

  constructor(status: number, message: string, field?: string) {
    super(message)
    this.name = 'InboxApiError'
    this.status = status
    this.field = field
  }
}

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

function staffToken(): string | null {
  try {
    return clientFor('staff').authStore.token || null
  } catch {
    return null
  }
}

async function readPayload(response: Response): Promise<unknown> {
  const type = response.headers.get('Content-Type') ?? ''
  if (!type.includes('application/json')) return null
  return response.json().catch(() => null)
}

function errorMessage(payload: unknown, status: number): { message: string; field?: string } {
  if (payload && typeof payload === 'object') {
    const candidate = payload as { message?: unknown; errors?: Record<string, unknown> }
    if (candidate.errors && typeof candidate.errors === 'object') {
      for (const [field, value] of Object.entries(candidate.errors)) {
        if (Array.isArray(value) && typeof value[0] === 'string') {
          return { message: value[0], field }
        }
      }
    }
    if (typeof candidate.message === 'string' && candidate.message) {
      return { message: candidate.message }
    }
  }
  if (status === 403) return { message: 'You do not have access to the inbox.' }
  if (status === 404) return { message: 'The inbox item was not found.' }
  if (status === 422) return { message: 'Check the highlighted fields.' }
  return { message: 'The inbox request failed.' }
}

async function jsonRequest(method: string, url: string, body?: unknown): Promise<unknown> {
  const token = staffToken()
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const response = await fetch(url, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const payload = await readPayload(response)
  if (!response.ok) {
    const detail = errorMessage(payload, response.status)
    throw new InboxApiError(response.status, detail.message, detail.field)
  }
  return payload
}

export const inboxApi: InboxApi = {
  async list(slug) {
    const payload = (await jsonRequest('GET', `${companyBase(slug)}/inbox`)) as { items?: InboxItem[] } | null
    return payload?.items ?? []
  },
  async upload(slug, files) {
    const token = staffToken()
    const form = new FormData()
    for (const file of files) form.append('files', file, file.name)
    const headers: Record<string, string> = { Accept: 'application/json' }
    if (token) headers.Authorization = `Bearer ${token}`
    const response = await fetch(`${companyBase(slug)}/inbox`, { method: 'POST', headers, body: form })
    const payload = await readPayload(response)
    if (!response.ok) {
      const detail = errorMessage(payload, response.status)
      throw new InboxApiError(response.status, detail.message, detail.field)
    }
    return ((payload as { items?: InboxItem[] } | null)?.items ?? []) as InboxItem[]
  },
  async get(slug, id) {
    return (await jsonRequest('GET', `${companyBase(slug)}/inbox/${id}`)) as InboxDetail
  },
  async dismiss(slug, id) {
    return (await jsonRequest('POST', `${companyBase(slug)}/inbox/${id}/dismiss`)) as InboxItem
  },
  async promote(slug, id, payload) {
    return (await jsonRequest('POST', `${companyBase(slug)}/inbox/${id}/promote`, payload)) as PromotionResult
  },
}
