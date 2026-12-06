import type { AccountSummary } from '@/accounting/api'
import { clientFor } from '@/auth/clients'

/**
 * Staff reference lists.
 *
 * GET  /api/lineledger/companies/{slug}/reference-lists/{kind}
 * POST /api/lineledger/companies/{slug}/reference-lists/{kind}
 * PUT  /api/lineledger/companies/{slug}/reference-lists/{kind}/{id}
 *
 * Reads project the company's rows; writes delegate to the REST v1 adapters so
 * the settings editor and machine clients share one validation surface.
 */

const API_PREFIX = '/api/lineledger/companies'

export type ReferenceListKind =
  | 'payment-terms'
  | 'payment-methods'
  | 'tax-agencies'
  | 'tax-codes'
  | 'classifications'
  | 'locations'
  | 'funds'
  | 'item-categories'
  | 'asset-categories'
  | 'items'
  | 'tax-authorities'

export interface PaymentTermRow {
  id: number
  record_id: string
  name: string
  days: number
  is_active: boolean
}

export interface PaymentMethodRow {
  id: number
  record_id: string
  name: string
  is_cheque: boolean
  is_card: boolean
  is_active: boolean
}

export interface TaxAgencyRow {
  id: number
  record_id: string
  name: string
  registration_number: string
  payable_account_id: number
  is_active: boolean
}

export interface TaxCodeRow {
  id: number
  record_id: string
  code: string
  name: string
  rate: string
  agency_id: number
  applies_to: string
  is_recoverable: boolean
  is_active: boolean
}

export interface ItemCategoryRow {
  id: number
  record_id: string
  name: string
  parent_id: number
  parent_name: string
  is_active: boolean
}

export interface ClassificationRow {
  id: number
  record_id: string
  name: string
  is_active: boolean
}

export interface LocationRow {
  id: number
  record_id: string
  name: string
  is_active: boolean
}

export type FundType = 'general' | 'restricted' | 'endowment'

export interface FundRow {
  id: number
  record_id: string
  name: string
  fund_type: FundType
  is_default: boolean
  is_active: boolean
}

export interface AssetCategoryRow {
  id: number
  record_id: string
  name: string
  description: string
  default_asset_account_id: number
  default_accumulated_depreciation_account_id: number
  default_depreciation_expense_account_id: number
  default_useful_life_months: number
  is_active: boolean
}

export interface TaxAuthorityRow {
  key: string
  name: string
  account_name: string
}

export interface ItemRow {
  id: number
  record_id: string
  sku: string
  name: string
  is_active: boolean
}

export interface CatalogItemRow extends ItemRow {
  track_inventory: boolean
  description: string
  income_account_id: number
  expense_account_id: number
  default_price_cents: number
  default_tax_code_id: number
  default_secondary_tax_code_id: number
}

export interface ReferenceListResponse<T> {
  kind: ReferenceListKind
  items: T[]
}

export interface ReferenceListWriteHeaders {
  token?: string
  version?: string
}

/** POST/PUT body. Each kind uses the field names of its REST v1 adapter. */
export type ReferenceListPayload = Record<string, unknown>

export type ListAccountOption = Pick<AccountSummary, 'id' | 'code' | 'name' | 'type' | 'subtype' | 'active'>

export type ImportableList = 'items' | 'item-categories'

export interface ListImportResult {
  is_dry_run: boolean
  preview_rows: { row: number; sku?: string; name: string; action: string }[]
  errors: { row: number; message: string }[]
  created_ids: number[]
  summary: { created: number; skipped_existing: number; rows: number }
}

export interface ReferenceListsApi {
  get<T>(slug: string, kind: ReferenceListKind): Promise<ReferenceListResponse<T>>
  create(slug: string, kind: ReferenceListKind, payload: ReferenceListPayload): Promise<unknown>
  update(
    slug: string,
    kind: ReferenceListKind,
    id: number,
    payload: ReferenceListPayload,
    headers?: ReferenceListWriteHeaders,
  ): Promise<unknown>
  remove(slug: string, kind: ReferenceListKind, id: number, headers?: ReferenceListWriteHeaders): Promise<unknown>
}

export interface ReferenceListsApiOptions {
  fetchImpl?: typeof fetch
  token?: () => string | null
  baseUrl?: string
}

export class ReferenceListsApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'ReferenceListsApiError'
    this.status = status
    this.payload = payload
  }
}

export function createReferenceListsApi(options: ReferenceListsApiOptions = {}): ReferenceListsApi & {
  chequePayee(slug: string, id: number): Promise<ChequePayeeDefaults>
  formOptions<T>(slug: string, purpose: string, kind: string, editingID?: unknown): Promise<ReferenceListResponse<T>>
  accountOptions(slug: string, list: 'items' | 'asset-categories' | 'tax-agencies', editingID?: number): Promise<ListAccountOption[]>
  template(slug: string, list: ImportableList): Promise<{ blob: Blob; filename: string }>
  importCSV(slug: string, list: ImportableList, mode: 'preview' | 'commit', file: File): Promise<ListImportResult>
} {
  const baseURL = options.baseUrl ?? ''

  async function request<T>(
    path: string,
    init: { method?: string; payload?: ReferenceListPayload; lock?: ReferenceListWriteHeaders; form?: FormData } = {},
    download?: (response: Response) => Promise<T>,
  ): Promise<T> {
    const headers = new Headers({ Accept: 'application/json' })
    const token = options.token ? options.token() : clientFor('staff').authStore.token || null
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    if (init.payload !== undefined) {
      headers.set('Content-Type', 'application/json')
    }
    if (init.lock?.token) {
      headers.set('X-Edit-Lock-Token', init.lock.token)
    }
    if (init.lock?.version) {
      headers.set('X-Edit-Lock-Version', init.lock.version)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    const response = await fetchImpl(`${baseURL}${path}`, {
      method: init.method ?? 'GET',
      headers,
      body: init.payload !== undefined ? JSON.stringify(init.payload) : init.form,
    })
    if (download && response.ok) return download(response)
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
      const row = payload && typeof payload === 'object' ? (payload as Record<string, unknown>) : {}
      throw new ReferenceListsApiError(
        response.status,
        typeof row.message === 'string' ? row.message : `Reference list request failed (${response.status}).`,
        payload,
      )
    }
    return payload as T
  }

  return {
    chequePayee(slug, id) {
      return request(`${API_PREFIX}/${encodeURIComponent(slug)}/cheques/payee-defaults?payee_id=${id}`)
    },
    formOptions<T>(slug: string, purpose: string, kind: string, editingID?: unknown) {
      const base = `${API_PREFIX}/${encodeURIComponent(slug)}`
      const picker = encodeURIComponent(kind)
      const optionsPath: Record<string, string> = {
        bills: 'bills/options',
        budgets: 'budgets/options',
        expenses: 'expenses/options',
        'inventory-settings': 'settings/inventory',
      }
      const path = optionsPath[purpose]
      const endpoint = path
        ? `${path}?picker=${picker}`
        : `form-options/${encodeURIComponent(purpose)}/${picker}`
      const saved = typeof editingID === 'string' && /^[1-9][0-9]*$/.test(editingID)
        ? `${endpoint.includes('?') ? '&' : '?'}editing_id=${editingID}`
        : ''
      return request<ReferenceListResponse<T>>(`${base}/${endpoint}${saved}`)
    },
    async accountOptions(slug: string, list: 'items' | 'asset-categories' | 'tax-agencies', editingID?: number) {
      const result = await request<{ items: ListAccountOption[] }>(`${API_PREFIX}/${encodeURIComponent(slug)}/settings/lists/${list}/account-options${editingID ? `?editing_id=${editingID}` : ''}`)
      return result.items
    },
    template(slug: string, list: ImportableList) {
      return request(`${API_PREFIX}/${encodeURIComponent(slug)}/settings/lists/${list}/template`, {}, async (response) => ({
        blob: await response.blob(),
        filename: response.headers.get('Content-Disposition')?.match(/filename="([^"]+)"/)?.[1] ?? `${list}-template.csv`,
      }))
    },
    importCSV(slug: string, list: ImportableList, mode: 'preview' | 'commit', file: File) {
      const form = new FormData()
      form.set('file', file)
      return request<ListImportResult>(`${API_PREFIX}/${encodeURIComponent(slug)}/settings/lists/${list}/import/${mode}`, { method: 'POST', form })
    },
    get<T>(slug: string, kind: ReferenceListKind) {
      return request<ReferenceListResponse<T>>(
        `${API_PREFIX}/${encodeURIComponent(slug)}/reference-lists/${kind}`,
      )
    },
    create(slug, kind, payload) {
      return request(`${API_PREFIX}/${encodeURIComponent(slug)}/reference-lists/${kind}`, {
        method: 'POST',
        payload,
      })
    },
    update(slug, kind, id, payload, lock) {
      return request(`${API_PREFIX}/${encodeURIComponent(slug)}/reference-lists/${kind}/${id}`, {
        method: 'PUT',
        payload,
        lock,
      })
    },
    remove(slug, kind, id, lock) {
      return request(`${API_PREFIX}/${encodeURIComponent(slug)}/reference-lists/${kind}/${id}`, {
        method: 'DELETE',
        lock,
      })
    },
  }
}

export const referenceListsApi = createReferenceListsApi()

export type FormAccountOption = ListAccountOption &
  Pick<AccountSummary, 'currency_code' | 'default_tax_code_id' | 'cash_flow_activity' | 'use_in_transfers'>

export interface FormContactOption {
  id: number
  display_name: string
  active?: boolean
  is_customer?: boolean
  is_vendor?: boolean
  is_employee?: boolean
  is_other_name?: boolean
  default_terms_id?: number
  default_tax_code_id?: number
  currency_code?: string
  account_no?: string
}

export function formReferenceOptions(purpose: string, editingID?: () => unknown): Pick<ReferenceListsApi, 'get'> {
  return {
    get: (slug, kind) => referenceListsApi.formOptions(slug, purpose, kind, editingID?.()),
  }
}

export async function formAccountOptions(slug: string, purpose: string, editingID?: unknown): Promise<FormAccountOption[]> {
  return (await referenceListsApi.formOptions<FormAccountOption>(slug, purpose, 'accounts', editingID)).items
}

export async function formContactOptions(slug: string, purpose: string, editingID?: unknown): Promise<FormContactOption[]> {
  return (await referenceListsApi.formOptions<FormContactOption>(slug, purpose, 'contacts', editingID)).items
}

export interface ChequePayeeDefaults {
  account_no?: string
  billing_line1?: string
  billing_line2?: string
  billing_city?: string
  billing_region?: string
  billing_postal_code?: string
  billing_country?: string
}
