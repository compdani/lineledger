import { describe, expect, it } from 'vitest'
import {
  InventoryApiError,
  createInventoryApi,
  isPositiveQtyChange,
  isValidQtyChange,
  type InventoryApi,
  type ItemResult,
} from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
  body: unknown
}

function installFetch(
  respond: (call: CapturedCall) => Response,
): { calls: CapturedCall[]; fetchImpl: typeof fetch } {
  const calls: CapturedCall[] = []
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const call: CapturedCall = {
      url: String(input),
      method: (init?.method ?? 'GET').toUpperCase(),
      headers: new Headers(init?.headers),
      body: init?.body,
    }
    calls.push(call)
    return respond(call)
  }) as typeof fetch
  return { calls, fetchImpl }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  })
}

function client(respond: (call: CapturedCall) => Response): {
  api: InventoryApi
  calls: CapturedCall[]
} {
  const { calls, fetchImpl } = installFetch(respond)
  const api = createInventoryApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls }
}

const BASE = '/api/lineledger/companies/acme'

function item(id: number, sku: string, name: string): ItemResult {
  return {
    id,
    item_category_id: 0,
    sku,
    name,
    description: '',
    type: 'inventory',
    track_inventory: true,
    income_account_id: 0,
    expense_account_id: 0,
    inventory_asset_account_id: 0,
    cogs_account_id: 0,
    default_price_cents: 0,
    reorder_point: '0',
    qty_on_hand: '0',
    avg_cost_cents: 0,
    active: true,
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function adjustment(id: number) {
  return {
    id,
    adjustment_no: `ADJ-${String(id).padStart(6, '0')}`,
    adjustment_date: '2026-03-01',
    reason: 'opening_balance' as const,
    notes: '',
    status: 'draft',
    journal_entry_id: 0,
    posted_at: '',
    voided_at: '',
    lines: [],
    created: '2026-03-01 00:00:00.000Z',
    updated: '2026-03-01 00:00:00.000Z',
  }
}

describe('inventory API client', () => {
  it('lists item categories with cursor pagination and the staff token', async () => {
    const { api, calls } = client(() =>
      jsonResponse({
        items: [{ id: 3, name: 'Parts', created: '', updated: '' }],
        next_after: 3,
      }),
    )

    const page = await api.listItemCategories('acme', { limit: 50, after: 2 })

    expect(page.next_after).toBe(3)
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/item-categories`)
    expect(url.searchParams.get('limit')).toBe('50')
    expect(url.searchParams.get('after')).toBe('2')
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('content-type')).toBeNull()
  })

  it('paginates listAllItemCategories through every next_after cursor', async () => {
    const { api, calls } = client((call) => {
      const after = new URL(call.url, 'http://line.test').searchParams.get('after')
      if (after === null) {
        return jsonResponse({
          items: [{ id: 1, name: 'Parts', created: '', updated: '' }],
          next_after: 1,
        })
      }
      return jsonResponse({
        items: [{ id: 2, name: 'Supplies', created: '', updated: '' }],
        next_after: null,
      })
    })

    const categories = await api.listAllItemCategories('acme')

    expect(categories.map((category) => category.id)).toEqual([1, 2])
    expect(calls).toHaveLength(2)
    expect(new URL(calls[0].url, 'http://line.test').searchParams.get('limit')).toBe('100')
    expect(new URL(calls[1].url, 'http://line.test').searchParams.get('after')).toBe('1')
  })

  it('creates an item category with a JSON body', async () => {
    const { api, calls } = client(() =>
      jsonResponse({ id: 4, name: 'Tools', created: '', updated: '' }, 201),
    )

    const created = await api.createItemCategory('acme', { name: 'Tools' })

    expect(created.id).toBe(4)
    expect(calls[0].url).toBe(`${BASE}/item-categories`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].headers.get('content-type')).toBe('application/json')
    expect(JSON.parse(String(calls[0].body))).toEqual({ name: 'Tools' })
  })

  it('lists items and paginates the full catalog', async () => {
    const { api, calls } = client((call) => {
      const url = new URL(call.url, 'http://line.test')
      if (url.pathname === `${BASE}/items`) {
        const after = url.searchParams.get('after')
        if (after === '1') {
          return jsonResponse({ items: [item(2, 'SKU-2', 'Gadget')], next_after: null })
        }
        if (after === null) {
          return jsonResponse({ items: [item(1, 'SKU-1', 'Widget')], next_after: 1 })
        }
        return jsonResponse({ items: [item(5, 'SKU-5', 'Cursor')], next_after: null })
      }
      return jsonResponse(item(3, 'SKU-3', 'Single'))
    })

    const page = await api.listItems('acme', { limit: 25, after: 7 })
    expect(page.items[0].sku).toBe('SKU-5')
    const listURL = new URL(calls[0].url, 'http://line.test')
    expect(listURL.pathname).toBe(`${BASE}/items`)
    expect(listURL.searchParams.get('limit')).toBe('25')
    expect(listURL.searchParams.get('after')).toBe('7')

    const all = await api.listAllItems('acme')
    expect(all.map((row) => row.id)).toEqual([1, 2])
  })

  it('creates an item without an ID or expected_updated and only chosen optional fields', async () => {
    const { api, calls } = client(() => jsonResponse(item(8, 'SKU-8', 'Widget'), 201))

    await api.createItem('acme', {
      sku: 'SKU-8',
      name: 'Widget',
      description: 'A widget',
      type: 'inventory',
      track_inventory: true,
      default_price_cents: 1250,
      reorder_point: '5',
      active: true,
    })

    expect(calls[0].url).toBe(`${BASE}/items`)
    expect(calls[0].method).toBe('POST')
    const body = JSON.parse(String(calls[0].body))
    expect(body).toEqual({
      sku: 'SKU-8',
      name: 'Widget',
      description: 'A widget',
      type: 'inventory',
      track_inventory: true,
      default_price_cents: 1250,
      reorder_point: '5',
      active: true,
    })
    expect(body).not.toHaveProperty('id')
    expect(body).not.toHaveProperty('expected_updated')
  })

  it('updates an item by path with expected_updated in the PUT body', async () => {
    const { api, calls } = client(() => jsonResponse(item(8, 'SKU-8', 'Widget')))

    await api.updateItem('acme', 8, {
      expected_updated: '2026-01-05 10:00:00.000Z',
      item_category_id: 2,
      sku: 'SKU-8',
      name: 'Widget',
      description: '',
      type: 'inventory',
      track_inventory: true,
      income_account_id: 10,
      expense_account_id: 11,
      inventory_asset_account_id: 12,
      cogs_account_id: 13,
      default_price_cents: 1500,
      reorder_point: '0',
      active: false,
    })

    expect(calls[0].url).toBe(`${BASE}/items/8`)
    expect(calls[0].method).toBe('PUT')
    const body = JSON.parse(String(calls[0].body))
    expect(body.expected_updated).toBe('2026-01-05 10:00:00.000Z')
    expect(body.item_category_id).toBe(2)
    expect(body.active).toBe(false)
    expect(body).not.toHaveProperty('id')
  })

  it('lists adjustments and loads one adjustment with its lines', async () => {
    const detail = {
      ...adjustment(9),
      lines: [
        { id: 1, item_id: 2, qty_change: '5', unit_cost_cents: 100, value_cents: 500, line_order: 0 },
      ],
    }
    const { api, calls } = client((call) => {
      if (call.url.endsWith('/stock-adjustments/9')) {
        return jsonResponse(detail)
      }
      return jsonResponse({ items: [adjustment(9)], next_after: 9 })
    })

    const page = await api.listStockAdjustments('acme', { limit: 20 })
    expect(page.next_after).toBe(9)
    const listURL = new URL(calls[0].url, 'http://line.test')
    expect(listURL.pathname).toBe(`${BASE}/stock-adjustments`)
    expect(listURL.searchParams.get('limit')).toBe('20')

    const loaded = await api.getStockAdjustment('acme', 9)
    expect(loaded.lines).toHaveLength(1)
    expect(calls[1].url).toBe(`${BASE}/stock-adjustments/9`)
    expect(calls[1].method).toBe('GET')

    const all = await api.listAllStockAdjustments('acme')
    expect(all.map((row) => row.id)).toEqual([9])
  })

  it('creates a draft adjustment with signed quantities and null costs on decreases', async () => {
    const { api, calls } = client(() => jsonResponse(adjustment(12), 201))

    await api.createStockAdjustment('acme', {
      adjustment_date: '2026-03-01',
      reason: 'recount',
      notes: 'Cycle count',
      lines: [
        { item_id: 2, qty_change: '5.5', unit_cost_cents: 250 },
        { item_id: 3, qty_change: '-2', unit_cost_cents: null },
      ],
    })

    expect(calls[0].url).toBe(`${BASE}/stock-adjustments`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].headers.get('content-type')).toBe('application/json')
    expect(JSON.parse(String(calls[0].body))).toEqual({
      adjustment_date: '2026-03-01',
      reason: 'recount',
      notes: 'Cycle count',
      lines: [
        { item_id: 2, qty_change: '5.5', unit_cost_cents: 250 },
        { item_id: 3, qty_change: '-2', unit_cost_cents: null },
      ],
    })
  })

  it('posts an adjustment with its offset account and voids another', async () => {
    const { api, calls } = client(() => jsonResponse({ ...adjustment(12), status: 'posted' }))

    await api.postStockAdjustment('acme', 12, { offset_account_id: 31 })
    await api.voidStockAdjustment('acme', 12)

    expect(calls.map((call) => [call.url, call.method])).toEqual([
      [`${BASE}/stock-adjustments/12/actions/post`, 'POST'],
      [`${BASE}/stock-adjustments/12/actions/void`, 'POST'],
    ])
    expect(JSON.parse(String(calls[0].body))).toEqual({ offset_account_id: 31 })
    expect(calls[0].headers.get('content-type')).toBe('application/json')
    expect(calls[1].body).toBeUndefined()
    expect(calls[1].headers.get('content-type')).toBeNull()
  })

  it('requests the valuation report as of a date', async () => {
    const report = {
      as_of: '2026-03-31',
      costing_method: 'fifo',
      items: [],
      total_valuation_cents: 0,
      ledger_inventory_balance_cents: 0,
      difference_cents: 0,
    }
    const { api, calls } = client(() => jsonResponse(report))

    const result = await api.getInventoryValuation('acme', '2026-03-31')

    expect(result.costing_method).toBe('fifo')
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/reports/inventory-valuation`)
    expect(url.searchParams.get('as_of')).toBe('2026-03-31')
    expect(calls[0].method).toBe('GET')
  })

  it('surfaces conflict messages and network failures', async () => {
    const conflict = client(() => jsonResponse({ message: 'The item changed.' }, 409))
    const error = await conflict.api
      .updateItem('acme', 8, {
        sku: '',
        name: 'Widget',
        description: '',
        type: 'inventory',
        track_inventory: true,
        default_price_cents: 0,
        reorder_point: '0',
        active: true,
      })
      .catch((err: unknown) => err)
    expect(error).toBeInstanceOf(InventoryApiError)
    expect((error as InventoryApiError).status).toBe(409)
    expect((error as InventoryApiError).message).toBe('The item changed.')

    const offline = createInventoryApi({
      token: () => 'staff-token',
      fetchImpl: (async () => {
        throw new Error('offline')
      }) as typeof fetch,
    })
    const networkError = await offline.listItems('acme').catch((err: unknown) => err)
    expect(networkError).toBeInstanceOf(InventoryApiError)
    expect((networkError as InventoryApiError).status).toBe(0)
  })
})

describe('inventory quantity validation', () => {
  it('accepts signed decimals within the server grammar', () => {
    expect(isValidQtyChange('1')).toBe(true)
    expect(isValidQtyChange('0.5')).toBe(true)
    expect(isValidQtyChange('123456789012')).toBe(true)
    expect(isValidQtyChange('1.2345')).toBe(true)
    expect(isValidQtyChange('-2')).toBe(true)
    expect(isValidQtyChange(' 5.25 ')).toBe(true)
  })

  it('rejects zero, malformed, and over-precise quantities', () => {
    expect(isValidQtyChange('0')).toBe(false)
    expect(isValidQtyChange('-0')).toBe(false)
    expect(isValidQtyChange('0.0000')).toBe(false)
    expect(isValidQtyChange('')).toBe(false)
    expect(isValidQtyChange('1.23456')).toBe(false)
    expect(isValidQtyChange('01')).toBe(false)
    expect(isValidQtyChange('1,000')).toBe(false)
    expect(isValidQtyChange('1e3')).toBe(false)
    expect(isValidQtyChange('1234567890123')).toBe(false)
  })

  it('distinguishes positive changes from decreases', () => {
    expect(isPositiveQtyChange('2')).toBe(true)
    expect(isPositiveQtyChange('0.5')).toBe(true)
    expect(isPositiveQtyChange('-2')).toBe(false)
    expect(isPositiveQtyChange('0')).toBe(false)
  })
})
