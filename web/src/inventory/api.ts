import type { ReferenceListWriteHeaders } from '@/reference/api'
import { clientFor } from '@/auth/clients'

/**
 * Inventory workspace API: item categories, the item catalog, stock
 * adjustments (draft, post, void), and the inventory valuation report.
 *
 * Every request uses the active staff PocketBase bearer token and mirrors the
 * routes registered in internal/web/inventory.go. Amounts are exact integer
 * cents on the wire and in this module; display formatting never performs
 * floating point accounting.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export type ItemType = 'inventory' | 'non_inventory' | 'service' | 'other_charge' | 'bundle'

export type StockAdjustmentReason =
  | 'opening_balance'
  | 'recount'
  | 'write_off'
  | 'damage'
  | 'shrinkage'
  | 'other'

export type StockAdjustmentStatus = 'draft' | 'posted' | 'voided' | (string & {})

export type CostingMethod = 'fifo' | 'weighted_average' | (string & {})

export interface ItemCategoryResult {
  parent_id?: number
  is_active?: boolean
  id: number
  name: string
  created: string
  updated: string
}

export interface ItemCategoryListResponse {
  items: ItemCategoryResult[]
  next_after: number | null
}

export interface ItemCategorySavePayload {
  parent_id?: number
  is_active?: boolean
  name: string
}

export interface ItemResult {
  id: number
  /** Native PocketBase id used by the staff edit lease. */
  record_id?: string
  item_category_id: number
  sku: string
  name: string
  description: string
  type: ItemType
  track_inventory: boolean
  income_account_id: number
  expense_account_id: number
  inventory_asset_account_id: number
  cogs_account_id: number
  default_price_cents: number
  reorder_point: string
  qty_on_hand: string
  avg_cost_cents: number
  low_stock?: boolean
  value_cents?: number
  active: boolean
  default_tax_code_id?: number
  default_secondary_tax_code_id?: number
  components?: ItemComponent[]
  created: string
  updated: string
}

export interface ItemComponent {
  component_item_id: number
  quantity: string
  name?: string
  track_inventory?: boolean
}

type InventoryPageMeta = { page: number; per_page: number; total: number; total_pages: number }

export interface ItemListResponse {
  items: ItemResult[]
  next_after: number | null
  meta?: InventoryPageMeta
  total_value_cents?: number
}

/**
 * POST/PUT .../items body. The public ID belongs in the path, never the body;
 * edits echo the loaded `updated` timestamp as `expected_updated`. A create
 * must omit `expected_updated` entirely.
 */
export interface ItemSavePayload {
  expected_updated?: string
  item_category_id?: number
  sku: string
  name: string
  description: string
  type: ItemType
  track_inventory: boolean
  income_account_id?: number
  expense_account_id?: number
  inventory_asset_account_id?: number
  cogs_account_id?: number
  default_price_cents: number
  reorder_point: string
  active: boolean
  /** Zero clears the optional primary default tax code. */
  default_tax_code_id?: number
  /** Zero clears the optional secondary default tax code. */
  default_secondary_tax_code_id?: number
  components?: Array<{ component_item_id: number; quantity: string }>
  opening_qty?: string
  opening_cost_cents?: number
}

export interface StockAdjustmentLineInput {
  class_id?: number
  location_id?: number
  item_id: number
  /** Signed decimal quantity, e.g. "12.5" or "-3". */
  qty_change: string
  /** Required when the quantity is positive; null for decreases. */
  unit_cost_cents: number | null
}

export interface StockAdjustmentSavePayload {
  adjustment_date: string
  reason: StockAdjustmentReason
  notes: string
  lines: StockAdjustmentLineInput[]
}

export interface StockAdjustmentPostPayload {
  offset_account_id: number
}

export interface StockAdjustmentLineResult {
  class_id?: number
  location_id?: number
  id: number
  item_id: number
  qty_change: string
  unit_cost_cents: number
  value_cents: number
  line_order: number
}

export interface StockAdjustmentResult {
  line_count?: number
  id: number
  adjustment_no: string
  adjustment_date: string
  reason: StockAdjustmentReason
  notes: string
  status: StockAdjustmentStatus
  journal_entry_id: number
  posted_at: string
  voided_at: string
  lines: StockAdjustmentLineResult[]
  created: string
  updated: string
}

export interface StockAdjustmentListResponse {
  items: StockAdjustmentResult[]
  next_after: number | null
  meta?: InventoryPageMeta
}

export interface InventoryLayerView {
  id: number
  layer_date: string
  qty_initial: string
  qty_remaining: string
  unit_cost_cents: number
  sequence_order: number
}

export interface InventoryValuationItem {
  id: number
  sku: string
  name: string
  qty_on_hand: string
  avg_cost_cents: number
  total_value_cents: number
  layers: InventoryLayerView[]
}

export interface InventoryValuationReport {
  as_of: string
  costing_method: CostingMethod
  items: InventoryValuationItem[]
  total_valuation_cents: number
  ledger_inventory_balance_cents: number
  difference_cents: number
}

export interface ListInventoryOptions {
  page?: number
  q?: string
  low?: boolean
  limit?: number
  after?: number
}

export interface InventorySettings {
  costing_method: CostingMethod
  can_change_costing_method: boolean
  default_inventory_asset_account_id: number
  default_inventory_asset_account_name?: string
  default_cogs_account_id: number
  default_cogs_account_name?: string
}

export interface InventorySettingsSave {
  costing_method?: CostingMethod
  default_inventory_asset_account_id: number
  default_cogs_account_id: number
}

export interface ItemHistoryRow {
  id: number
  movement_date: string
  source: string
  source_id: number
  journal_entry_id?: number
  qty_change: string
  unit_cost_cents: number
  value_cents: number
  notes: string
  reversal: boolean
}

export interface ItemHistoryPage {
  items: ItemHistoryRow[]
  meta: { page: number; per_page: number; total: number; total_pages: number }
}

export interface InventoryApi {
  getItemHistory(slug: string, id: number, page: number, signal?: AbortSignal): Promise<ItemHistoryPage>
  listItemCategories(slug: string, opts?: ListInventoryOptions): Promise<ItemCategoryListResponse>
  listAllItemCategories(slug: string): Promise<ItemCategoryResult[]>
  createItemCategory(slug: string, payload: ItemCategorySavePayload): Promise<ItemCategoryResult>
  listItems(slug: string, opts?: ListInventoryOptions): Promise<ItemListResponse>
  listAllItems(slug: string): Promise<ItemResult[]>
  getItem(slug: string, id: number): Promise<ItemResult>
  createItem(slug: string, payload: ItemSavePayload): Promise<ItemResult>
  updateItem(slug: string, id: number, payload: ItemSavePayload, lease?: ReferenceListWriteHeaders): Promise<ItemResult>
  listStockAdjustments(
    slug: string,
    opts?: ListInventoryOptions,
  ): Promise<StockAdjustmentListResponse>
  listAllStockAdjustments(slug: string): Promise<StockAdjustmentResult[]>
  getStockAdjustment(slug: string, id: number): Promise<StockAdjustmentResult>
  createStockAdjustment(
    slug: string,
    payload: StockAdjustmentSavePayload,
  ): Promise<StockAdjustmentResult>
  postStockAdjustment(
    slug: string,
    id: number,
    payload: StockAdjustmentPostPayload,
  ): Promise<StockAdjustmentResult>
  voidStockAdjustment(slug: string, id: number): Promise<StockAdjustmentResult>
  getInventoryValuation(slug: string, asOf: string): Promise<InventoryValuationReport>
  getSettings(slug: string): Promise<InventorySettings>
  saveSettings(slug: string, payload: InventorySettingsSave): Promise<InventorySettings>
}

export interface InventoryApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class InventoryApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'InventoryApiError'
    this.status = status
    this.payload = payload
  }
}

const QUANTITY_PATTERN = /^-?(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,4})?$/

/**
 * Mirrors the server quantity grammar: an optional sign, at most 12 integer
 * digits, and at most 4 fractional digits. Zero is not a valid change.
 */
export function isValidQtyChange(raw: string): boolean {
  const trimmed = raw.trim()
  if (!QUANTITY_PATTERN.test(trimmed)) {
    return false
  }
  return Number.parseFloat(trimmed) !== 0
}

/** True when the quantity string is a valid, strictly positive change. */
export function isPositiveQtyChange(raw: string): boolean {
  return isValidQtyChange(raw) && !raw.trim().startsWith('-')
}

export function createInventoryApi(options: InventoryApiOptions = {}): InventoryApi {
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
      throw new InventoryApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new InventoryApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(path: string, method: string, body?: unknown): Promise<T> {
    return request<T>(path, {
      method,
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function collectionPath(
    slug: string,
    collection: string,
    opts: ListInventoryOptions = {},
  ): string {
    const query = new URLSearchParams()
    if (opts.limit !== undefined) {
      query.set('limit', String(opts.limit))
    }
    if (opts.after !== undefined) {
      query.set('after', String(opts.after))
    }
    if (opts.page !== undefined) query.set('page', String(opts.page))
    if (opts.q) query.set('q', opts.q)
    if (opts.low) query.set('low', '1')
    const suffix = query.toString()
    return `${companyBase(slug)}/${collection}${suffix ? `?${suffix}` : ''}`
  }

  async function listAll<T>(
    id: (item: T) => number,
    fetchPage: (after?: number) => Promise<{ items: T[]; next_after: number | null }>,
  ): Promise<T[]> {
    const items: T[] = []
    const seen = new Set<number>()
    let after: number | undefined
    for (let page = 0; page < 1000; page += 1) {
      const result = await fetchPage(after)
      for (const item of result.items) {
        const key = id(item)
        if (!seen.has(key)) {
          seen.add(key)
          items.push(item)
        }
      }
      const next = result.next_after
      if (next === null || next === undefined || next === after) {
        break
      }
      after = next
    }
    return items
  }

  function itemPath(slug: string, id: number): string {
    return `${companyBase(slug)}/items/${encodeURIComponent(String(id))}`
  }

  function adjustmentPath(slug: string, id: number): string {
    return `${companyBase(slug)}/stock-adjustments/${encodeURIComponent(String(id))}`
  }

  function listItemCategories(
    slug: string,
    opts: ListInventoryOptions = {},
  ): Promise<ItemCategoryListResponse> {
    return request<ItemCategoryListResponse>(collectionPath(slug, 'item-categories', opts))
  }

  function listItems(slug: string, opts: ListInventoryOptions = {}): Promise<ItemListResponse> {
    return request<ItemListResponse>(collectionPath(slug, 'items', opts))
  }

  function listStockAdjustments(
    slug: string,
    opts: ListInventoryOptions = {},
  ): Promise<StockAdjustmentListResponse> {
    return request<StockAdjustmentListResponse>(collectionPath(slug, 'stock-adjustments', opts))
  }

  return {
    listItemCategories,

    listAllItemCategories(slug) {
      return listAll<ItemCategoryResult>(
        (category) => category.id,
        (after) => listItemCategories(slug, { limit: 100, after }),
      )
    },

    createItemCategory(slug, payload) {
      return json<ItemCategoryResult>(`${companyBase(slug)}/item-categories`, 'POST', payload)
    },

    listItems,

    listAllItems(slug) {
      return listAll<ItemResult>((row) => row.id, (after) =>
        listItems(slug, { limit: 100, after }),
      )
    },

    getItem(slug, id) {
      return request<ItemResult>(itemPath(slug, id))
    },

    createItem(slug, payload) {
      return json<ItemResult>(`${companyBase(slug)}/items`, 'POST', payload)
    },

    updateItem(slug, id, payload, lease) {
      return request<ItemResult>(itemPath(slug, id), { method: 'PUT', body: payload as unknown as BodyInit, headers: itemLeaseHeaders(lease) })
    },

    listStockAdjustments,

    listAllStockAdjustments(slug) {
      return listAll<StockAdjustmentResult>(
        (row) => row.id,
        (after) => listStockAdjustments(slug, { limit: 100, after }),
      )
    },

    getItemHistory(slug, id, page, signal) {
      return request<ItemHistoryPage>(`${companyBase(slug)}/inventory/items/${id}/history?page=${page}`, { signal })
    },

    getStockAdjustment(slug, id) {
      return request<StockAdjustmentResult>(adjustmentPath(slug, id))
    },

    createStockAdjustment(slug, payload) {
      return json<StockAdjustmentResult>(`${companyBase(slug)}/stock-adjustments`, 'POST', payload)
    },

    postStockAdjustment(slug, id, payload) {
      return json<StockAdjustmentResult>(
        `${adjustmentPath(slug, id)}/actions/post`,
        'POST',
        payload,
      )
    },

    voidStockAdjustment(slug, id) {
      return json<StockAdjustmentResult>(`${adjustmentPath(slug, id)}/actions/void`, 'POST')
    },

    getInventoryValuation(slug, asOf) {
      const query = new URLSearchParams({ as_of: asOf })
      return request<InventoryValuationReport>(
        `${companyBase(slug)}/reports/inventory-valuation?${query.toString()}`,
      )
    },
    getSettings(slug) {
      return request<InventorySettings>(`${companyBase(slug)}/settings/inventory`)
    },
    saveSettings(slug, payload) {
      return request<InventorySettings>(`${companyBase(slug)}/settings/inventory`, {
        method: 'PUT',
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
  if (typeof payload === 'string' && payload.trim()) {
    return payload
  }
  return `Inventory request failed (${status}).`
}

/** Default client bound to the same-origin staff session. */
export const inventoryApi: InventoryApi = createInventoryApi()

function itemLeaseHeaders(lease?: ReferenceListWriteHeaders): HeadersInit | undefined {
  return lease?.token && lease.version ? { 'X-Edit-Lock-Token': lease.token, 'X-Edit-Lock-Version': lease.version } : undefined
}
