// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString, type AccountSummary } from '@/accounting/api'
import { clearCompanyFeaturesCache } from '@/companies/features'
import { en } from '@/i18n/en'
import type { ReferenceListsApi } from '@/reference/api'
import {
  InventoryApiError,
  type InventoryApi,
  type InventoryValuationReport,
  type ItemResult,
  type StockAdjustmentResult,
} from '@/inventory/api'
import InventoryView from './InventoryView.vue'

afterEach(() => {
  vi.clearAllMocks()
  vi.unstubAllGlobals()
  clearCompanyFeaturesCache()
})

function account(
  id: number,
  code: string,
  name: string,
  type: string,
  subtype: string,
): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: type === 'income' || type === 'liability' ? 'credit' : 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    default_tax_code_id: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

const ACCOUNTS = [
  account(10, '1000', 'Cash', 'asset', 'bank'),
  account(12, '1200', 'Inventory', 'asset', 'inventory'),
  account(40, '4000', 'Sales', 'income', 'income'),
  account(50, '5000', 'Cost of goods sold', 'expense', 'expense'),
  account(60, '6100', 'Inventory adjustments', 'expense', 'expense'),
]

function item(overrides: Partial<ItemResult> = {}): ItemResult {
  return {
    id: 2,
    item_category_id: 1,
    sku: 'SKU-2',
    name: 'Widget',
    description: '',
    type: 'inventory',
    track_inventory: true,
    income_account_id: 0,
    expense_account_id: 0,
    inventory_asset_account_id: 0,
    cogs_account_id: 0,
    default_price_cents: 1000,
    reorder_point: '0',
    qty_on_hand: '10',
    avg_cost_cents: 500,
    active: true,
    default_tax_code_id: 0,
    default_secondary_tax_code_id: 0,
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-02 03:04:05.000Z',
    ...overrides,
  }
}

function adjustment(
  id: number,
  overrides: Partial<StockAdjustmentResult> = {},
): StockAdjustmentResult {
  return {
    id,
    adjustment_no: `ADJ-${String(id).padStart(6, '0')}`,
    adjustment_date: '2026-03-01',
    reason: 'opening_balance',
    notes: '',
    status: 'draft',
    journal_entry_id: 0,
    posted_at: '',
    voided_at: '',
    lines: [],
    created: '2026-03-01 00:00:00.000Z',
    updated: '2026-03-01 00:00:00.000Z',
    ...overrides,
  }
}

function valuation(overrides: Partial<InventoryValuationReport> = {}): InventoryValuationReport {
  return {
    as_of: todayDateString(),
    costing_method: 'fifo',
    items: [
      {
        id: 2,
        sku: 'SKU-2',
        name: 'Widget',
        qty_on_hand: '4',
        avg_cost_cents: 500,
        total_value_cents: 2000,
        layers: [
          {
            id: 11,
            layer_date: '2026-03-01',
            qty_initial: '10',
            qty_remaining: '4',
            unit_cost_cents: 500,
            sequence_order: 1,
          },
        ],
      },
    ],
    total_valuation_cents: 2000,
    ledger_inventory_balance_cents: 2000,
    difference_cents: 0,
    ...overrides,
  }
}

function makeFake() {
  let itemLoads = 0
  let itemList: ItemResult[] = [item()]

  const listAllItems = vi.fn(async () => {
    itemLoads += 1
    return itemList
  })
  const listAllItemCategories = vi.fn(async () => [{ id: 1, name: 'Parts', created: '', updated: '' }])
  const listItems = vi.fn(async () => ({ items: itemList, next_after: null }))
  const listStockAdjustments = vi.fn(async () => ({ items: [
    adjustment(5),
    adjustment(6, { status: 'posted', posted_at: '2026-03-02 00:00:00.000Z' }),
    adjustment(7, { status: 'voided', voided_at: '2026-03-03 00:00:00.000Z' }),
  ], next_after: null }))
  const createItem = vi.fn(async (_slug: string, payload: Record<string, unknown>) =>
    item({ id: 99, ...(payload as Partial<ItemResult>), qty_on_hand: '0', avg_cost_cents: 0 }),
  )
  const updateItem = vi.fn(async (_slug: string, id: number, payload: Record<string, unknown>) =>
    item({ id, ...(payload as Partial<ItemResult>) }),
  )
  const createItemCategory = vi.fn(async (_slug: string, payload: { name: string }) => ({
    id: 2,
    name: payload.name,
    created: '',
    updated: '',
  }))
  const createStockAdjustment = vi.fn(async () => adjustment(123))
  const postStockAdjustment = vi.fn(async (_slug: string, id: number) =>
    adjustment(id, { status: 'posted', posted_at: '2026-03-04 00:00:00.000Z' }),
  )
  const voidStockAdjustment = vi.fn(async (_slug: string, id: number) =>
    adjustment(id, { status: 'voided', voided_at: '2026-03-05 00:00:00.000Z' }),
  )
  const getInventoryValuation = vi.fn(async () => valuation())

  const api = {
    listItemCategories: vi.fn(),
    listAllItemCategories,
    createItemCategory,
    listItems,
    listAllItems,
    createItem,
    updateItem,
    listStockAdjustments,
    listAllStockAdjustments: vi.fn(),
    getStockAdjustment: vi.fn(),
    createStockAdjustment,
    postStockAdjustment,
    voidStockAdjustment,
    getInventoryValuation,
  } as unknown as InventoryApi

  const accounts = {
    listAllAccounts: vi.fn(async () => ACCOUNTS),
  }

  return {
    api,
    accounts,
    listAllItems,
    listAllItemCategories,
    listStockAdjustments,
    createItem,
    updateItem,
    createItemCategory,
    createStockAdjustment,
    postStockAdjustment,
    voidStockAdjustment,
    getInventoryValuation,
    setItemList(next: ItemResult[]) {
      itemList = next
    },
    get itemLoads() {
      return itemLoads
    },
  }
}

async function mountView(fake: ReturnType<typeof makeFake>, options: { lists?: Pick<ReferenceListsApi, 'get'>; catalogOnly?: boolean } = {}) {
  if (!options.lists) vi.stubGlobal('fetch', vi.fn(async () => Response.json({ features: {} })))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/inventory', name: 'inventory', component: InventoryView },
      { path: '/:company/inventory/adjustments', name: 'inventory-adjustments', component: InventoryView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/inventory')
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InventoryView, {
    props: {
      api: fake.api,
      catalogOnly: options.catalogOnly,
      accounts: fake.accounts,
      ...(options.lists ? { lists: options.lists } : {}),
      taxApi: {
        listTaxCodes: async () => ({
          items: [
            {
              id: 7,
              tax_agency_id: 1,
              code: 'GST',
              name: 'Goods and services tax',
              rate: '5.00000',
              is_recoverable: true,
              is_active: true,
            },
            {
              id: 8,
              tax_agency_id: 1,
              code: 'PST',
              name: 'Provincial sales tax',
              rate: '7.00000',
              is_recoverable: true,
              is_active: true,
            },
          ],
        }),
      },
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper }
}

describe('InventoryView', () => {
  it('lists items with SKU, type, tracked flag, quantity, average cost, price, and active state', async () => {
    const fake = makeFake()
    fake.setItemList([
      item(),
      item({
        id: 3,
        sku: 'SKU-3',
        name: 'Repair service',
        type: 'service',
        track_inventory: false,
        qty_on_hand: '0',
        avg_cost_cents: 0,
        default_price_cents: 7500,
        active: false,
      }),
    ])
    const { wrapper } = await mountView(fake)

    expect(fake.listAllItems).toHaveBeenCalledWith('acme')
    const table = wrapper.get('[data-testid="item-table"]').text()
    expect(table).toContain('SKU-2')
    expect(table).toContain('Widget')
    expect(wrapper.get('[data-testid="item-qty-2"]').text()).toBe('10')
    expect(wrapper.get('[data-testid="item-avg-cost-2"]').text()).toBe('5.00')
    expect(wrapper.get('[data-testid="category-list"]').text()).toContain('Parts')
    const { wrapper: catalog } = await mountView(fake, { catalogOnly: true })
    const catalogTable = catalog.get('[data-testid="item-table"]').text()
    expect(catalogTable).toContain('Inventory')
    expect(catalogTable).toContain('Service')
    expect(catalogTable).toContain('No')
    expect(catalog.get('[data-testid="item-status-2"]').text()).toBe('Active')
    expect(catalog.get('[data-testid="item-status-3"]').text()).toBe('Inactive')
  })

  it('creates an item with exact cent price, a reorder point, and a category', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, { catalogOnly: true })

    await wrapper.get('[data-testid="new-item"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="item-type"]').element as HTMLSelectElement).value).toBe('service')
    expect(wrapper.get('[data-testid="item-type"]').text()).toContain('Other charge')
    await wrapper.get('[data-testid="item-type"]').setValue('inventory')
    await wrapper.get('[data-testid="item-sku"]').setValue('SKU-99')
    await wrapper.get('[data-testid="item-name"]').setValue('Widget')
    await wrapper.get('[data-testid="item-description"]').setValue('A widget')
    await wrapper.get('[data-testid="item-price"]').setValue('12.50')
    await wrapper.get('[data-testid="item-reorder"]').setValue('4')
    await wrapper.get('[data-testid="item-category"]').setValue('1')
    await wrapper.get('[data-testid="item-tax-code"]').setValue('7')
    await wrapper.get('[data-testid="item-secondary-tax-code"]').setValue('8')
    await flushPromises()

    await wrapper.get('[data-testid="item-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createItem).toHaveBeenCalledWith('acme', {
      sku: 'SKU-99',
      name: 'Widget',
      description: 'A widget',
      type: 'inventory',
      track_inventory: true,
      default_price_cents: 1250,
      reorder_point: '4',
      active: true,
      default_tax_code_id: 7,
      default_secondary_tax_code_id: 8,
      item_category_id: 1,
    })
    expect(fake.listAllItems).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="item-form"]').exists()).toBe(false)
    expect(wrapper.get('[role="status"]').text()).toContain('Widget')
  })

  it('offers Laravel account sets in the Lists item form', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, { catalogOnly: true })

    await wrapper.get('[data-testid="new-item"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="item-type"]').setValue('inventory')
    await flushPromises()

    expect(wrapper.get('#item-income-account').text()).toContain('1000 — Cash')
    expect(wrapper.get('#item-income-account').text()).toContain('5000 — Cost of goods sold')
    expect(wrapper.get('#item-expense-account').text()).toContain('4000 — Sales')
    expect(wrapper.get('#item-asset-account').text()).toContain('1200 — Inventory')
    expect(wrapper.get('#item-asset-account').text()).not.toContain('1000 — Cash')
    expect(wrapper.get('#item-cogs-account').text()).toContain('5000 — Cost of goods sold')
    expect(wrapper.get('#item-cogs-account').text()).not.toContain('4000 — Sales')
    expect(wrapper.get('#item-cogs-account').text()).not.toContain('1000 — Cash')
  })

  it('saves bundle components and opening quantity', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, { catalogOnly: true })

    await wrapper.get('[data-testid="new-item"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="item-name"]').setValue('Starter Kit')
    await wrapper.get('[data-testid="item-type"]').setValue('bundle')
    await flushPromises()
    await wrapper.get('[data-testid="add-component"]').trigger('click')
    await wrapper.get('[data-testid="component-item"]').setValue('2')
    await wrapper.get('[data-testid="component-qty"]').setValue('3')
    await wrapper.get('[data-testid="item-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createItem).toHaveBeenCalledWith('acme', expect.objectContaining({
      name: 'Starter Kit',
      type: 'bundle',
      components: [{ component_item_id: 2, quantity: '3' }],
    }))
  })

  it('edits an item with its expected_updated timestamp and reloads the catalog', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, { catalogOnly: true })

    await wrapper.get('[data-testid="edit-item-2"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="item-name"]').element as HTMLInputElement).value).toBe('Widget')
    expect((wrapper.get('[data-testid="item-price"]').element as HTMLInputElement).value).toBe('10.00')
    await wrapper.get('[data-testid="item-name"]').setValue('Widget Pro')
    await wrapper.get('[data-testid="item-price"]').setValue('11.25')
    await wrapper.get('[data-testid="item-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.updateItem).toHaveBeenCalledWith('acme', 2, {
      sku: 'SKU-2',
      name: 'Widget Pro',
      description: '',
      type: 'inventory',
      track_inventory: true,
      default_price_cents: 1125,
      reorder_point: '0',
      active: true,
      default_tax_code_id: 0,
      default_secondary_tax_code_id: 0,
      item_category_id: 1,
      expected_updated: '2026-01-02 03:04:05.000Z',
    }, undefined)
    expect(wrapper.get('[role="status"]').text()).toContain('Widget Pro')
  })

  it('handles a 409 by loading the latest item and letting the user save again', async () => {
    const fake = makeFake()
    const fresh = item({ name: 'Widget (server)', updated: '2026-07-01 00:00:00.000Z' })
    fake.updateItem
      .mockRejectedValueOnce(new InventoryApiError(409, 'The inventory record changed.'))
      .mockResolvedValueOnce(fresh)

    const { wrapper } = await mountView(fake, { catalogOnly: true })
    fake.listAllItems.mockImplementationOnce(async () => [fresh])

    await wrapper.get('[data-testid="edit-item-2"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="item-name"]').setValue('Widget Pro')
    await wrapper.get('[data-testid="item-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(wrapper.find('[data-testid="item-form"]').exists()).toBe(true)
    expect(wrapper.get('[role="alert"]').text()).toContain('changed since you opened it')
    expect(wrapper.find('[role="status"]').exists()).toBe(false)

    await wrapper.get('[data-testid="item-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.updateItem).toHaveBeenCalledTimes(2)
    expect(fake.updateItem.mock.calls[1][2]).toMatchObject({
      name: 'Widget Pro',
      expected_updated: '2026-07-01 00:00:00.000Z',
    })
    expect(wrapper.find('[data-testid="item-form"]').exists()).toBe(false)
  })

  it('keeps the Inventory item and category catalog read-only', async () => {
    const { wrapper } = await mountView(makeFake())

    expect(wrapper.get('[data-testid="category-list"]').text()).toContain('Parts')
    expect(wrapper.find('[data-testid="new-item"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="edit-item-2"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="category-form"]').exists()).toBe(false)
  })

  it('updates stock and adjustment searches as the user types', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    vi.useFakeTimers()
    try {
      await wrapper.get('[aria-label="Search by name or SKU"]').setValue('Widget')
      await vi.advanceTimersByTimeAsync(300)
      expect(fake.api.listItems).toHaveBeenLastCalledWith('acme', { page: 1, q: 'Widget', low: false })
      await wrapper.get('[data-testid="tab-adjustments"]').trigger('click')
      await flushPromises()
      await wrapper.get('[aria-label="Search by number or notes"]').setValue('Recount')
      await vi.advanceTimersByTimeAsync(300)
      expect(fake.listStockAdjustments).toHaveBeenLastCalledWith('acme', { page: 1, q: 'Recount' })
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('creates a draft adjustment with dynamic lines and only asks for cost on increases', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-adjustments"]').trigger('click')
    await wrapper.get('[data-testid="new-adjustment"]').trigger('click')
    expect(wrapper.find('[data-testid="adjustment-form"]').exists()).toBe(true)
    await wrapper.get(`dialog[aria-label="${en.inventoryAdjustmentFormHeading}"]`).trigger('cancel')
    expect(wrapper.find('[data-testid="adjustment-form"]').exists()).toBe(false)
    await wrapper.get('[data-testid="new-adjustment"]').trigger('click')
    await flushPromises()

    expect((wrapper.get('[data-testid="adjustment-reason"]').element as HTMLSelectElement).value).toBe('recount')
    expect(wrapper.find('[data-testid="line-cost-0"]').exists()).toBe(false)
    await wrapper.get('[data-testid="line-item-0"]').setValue('2')
    await wrapper.get('[data-testid="line-qty-0"]').setValue('5')
    await flushPromises()
    expect(wrapper.find('[data-testid="line-cost-0"]').exists()).toBe(true)
    await wrapper.get('[data-testid="line-cost-0"]').setValue('2.50')

    await wrapper.get('[data-testid="add-line"]').trigger('click')
    await wrapper.get('[data-testid="line-item-1"]').setValue('2')
    await wrapper.get('[data-testid="line-qty-1"]').setValue('-2')
    await flushPromises()
    expect(wrapper.find('[data-testid="line-cost-1"]').exists()).toBe(false)

    await wrapper.get('[data-testid="adjustment-reason"]').setValue('recount')
    await wrapper.get('[data-testid="adjustment-notes"]').setValue('Cycle count')
    await wrapper.get('[data-testid="adjustment-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createStockAdjustment).toHaveBeenCalledWith('acme', {
      adjustment_date: todayDateString(),
      reason: 'recount',
      notes: 'Cycle count',
      lines: [
        { item_id: 2, qty_change: '5', unit_cost_cents: 250 },
        { item_id: 2, qty_change: '-2', unit_cost_cents: null },
      ],
    })
    expect(fake.listStockAdjustments).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[role="status"]').text()).toContain('ADJ-000123')
    expect(wrapper.find('[data-testid="adjustment-form"]').exists()).toBe(false)
  })

  it('sends class and location on adjustment lines when the features are enabled', async () => {
    const fake = makeFake()
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      JSON.stringify({ features: { features_classes: true, features_locations: true } }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    )))
    const lists = {
      get: vi.fn(async (_slug: string, kind: string) => ({
        kind,
        items: kind === 'classifications'
          ? [{ id: 11, record_id: 'class-11', name: 'Warehouse', is_active: true }]
          : [{ id: 12, record_id: 'loc-12', name: 'Chicago', is_active: true }],
      })),
    } as unknown as Pick<ReferenceListsApi, 'get'>
    const { wrapper } = await mountView(fake, { lists })

    await wrapper.get('[data-testid="tab-adjustments"]').trigger('click')
    await wrapper.get('[data-testid="new-adjustment"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="line-item-0"]').setValue('2')
    await wrapper.get('[data-testid="line-qty-0"]').setValue('5')
    await flushPromises()
    await wrapper.get('[data-testid="line-class-0"]').setValue('11')
    await wrapper.get('[data-testid="line-location-0"]').setValue('12')
    await wrapper.get('[data-testid="adjustment-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createStockAdjustment).toHaveBeenCalledWith('acme', expect.objectContaining({
      lines: [{ class_id: 11, item_id: 2, location_id: 12, qty_change: '5', unit_cost_cents: 0 }],
    }))
  })

  it('defaults a positive adjustment without a unit cost to zero', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-adjustments"]').trigger('click')
    await wrapper.get('[data-testid="new-adjustment"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="line-item-0"]').setValue('2')
    await wrapper.get('[data-testid="line-qty-0"]').setValue('5')
    await wrapper.get('[data-testid="adjustment-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createStockAdjustment).toHaveBeenCalledWith('acme', expect.objectContaining({
      reason: 'recount',
      lines: [{ item_id: 2, qty_change: '5', unit_cost_cents: 0 }],
    }))
  })

  it('posts a draft with an offset account and voids a posted adjustment', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-adjustments"]').trigger('click')
    expect(wrapper.get('[data-testid="adjustment-status-5"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="adjustment-status-6"]').text()).toBe('Posted')
    expect(wrapper.get('[data-testid="adjustment-status-7"]').text()).toBe('Voided')
    expect(wrapper.find('[data-testid="post-adjustment-6"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="void-adjustment-5"]').exists()).toBe(false)

    await wrapper.get('[data-testid="post-adjustment-5"]').trigger('click')
    expect(wrapper.find('[data-testid="post-offset-account"]').exists()).toBe(true)
    await wrapper.get(`dialog[aria-label="${en.inventoryConfirmPost}"]`).trigger('cancel')
    expect(wrapper.find('[data-testid="post-offset-account"]').exists()).toBe(false)
    await wrapper.get('[data-testid="post-adjustment-5"]').trigger('click')
    await wrapper.get('[data-testid="post-offset-account"]').setValue('60')
    await wrapper.get('[data-testid="post-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.postStockAdjustment).toHaveBeenCalledWith('acme', 5, { offset_account_id: 60 })
    expect(fake.api.listItems).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[role="status"]').text()).toContain('ADJ-000005')
    expect(fake.listAllItems).toHaveBeenCalledTimes(2)

    await wrapper.get('[data-testid="void-adjustment-6"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.voidStockAdjustment).toHaveBeenCalledWith('acme', 6)
    expect(wrapper.get('[role="status"]').text()).toContain('ADJ-000006')
  })

  it('shows valuation totals, reconciliation, costing method, and open FIFO layers', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-valuation"]').trigger('click')
    await flushPromises()

    expect(fake.getInventoryValuation).toHaveBeenCalledWith('acme', todayDateString())
    expect(wrapper.get('[data-testid="costing-method"]').text()).toBe('FIFO')
    expect(wrapper.get('[data-testid="valuation-total"]').text()).toBe('20.00')
    expect(wrapper.get('[data-testid="valuation-ledger"]').text()).toBe('20.00')
    expect(wrapper.get('[data-testid="valuation-difference"]').text()).toBe('0.00')
    expect(wrapper.get('[data-testid="valuation-status"]').text()).toBe('Reconciled')
    expect(wrapper.get('[data-testid="valuation-row-2"]').text()).toContain('Widget')
    expect(wrapper.get('[data-testid="valuation-row-2"]').text()).toContain('4')
    expect(wrapper.get('[data-testid="valuation-value-2"]').text()).toBe('20.00')
    expect(wrapper.get('[data-testid="valuation-layer-11"]').text()).toBe(
      '2026-03-01 · 4/10 · 5.00',
    )
  })

  it('reloads valuation for a new as_of date and flags a variance', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    fake.getInventoryValuation.mockResolvedValueOnce(
      valuation({
        as_of: '2026-02-28',
        ledger_inventory_balance_cents: 1900,
        difference_cents: 100,
      }),
    )

    await wrapper.get('[data-testid="tab-valuation"]').trigger('click')
    await wrapper.get('[data-testid="valuation-date"]').setValue('2026-02-28')
    await wrapper.get('[data-testid="valuation-refresh"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.getInventoryValuation).toHaveBeenLastCalledWith('acme', '2026-02-28')
    expect(wrapper.get('[data-testid="valuation-ledger"]').text()).toBe('19.00')
    expect(wrapper.get('[data-testid="valuation-difference"]').text()).toBe('1.00')
    expect(wrapper.get('[data-testid="valuation-status"]').text()).toBe('Variance')
  })

  it('labels the weighted-average costing method', async () => {
    const fake = makeFake()
    fake.getInventoryValuation.mockResolvedValueOnce(
      valuation({ costing_method: 'weighted_average' }),
    )
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-valuation"]').trigger('click')
    expect(wrapper.get('[data-testid="costing-method"]').text()).toBe('Weighted Average')
  })
  it('shows only the catalog inside Settings Lists', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, { catalogOnly: true })

    expect(wrapper.find('[data-testid="item-avg-cost-2"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain(en.inventoryColAvgCost)
    expect(wrapper.find('[data-testid="inventory-tabs"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="category-list"]').exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'AppShell' }).exists()).toBe(false)
    // A Lists member may not read stock adjustments or the valuation.
    expect(fake.listStockAdjustments).not.toHaveBeenCalled()
    expect(fake.getInventoryValuation).not.toHaveBeenCalled()

    const workspace = (await mountView(makeFake())).wrapper
    expect(workspace.find('[data-testid="item-avg-cost-2"]').exists()).toBe(true)
    expect(workspace.findComponent({ name: 'AppShell' }).exists()).toBe(true)
  })

  it('loads the components before editing a bundle, or does not open it', async () => {
    const bundle = item({ id: 8, name: 'Kit', type: 'bundle' })
    const fake = makeFake()
    fake.setItemList([item(), bundle])
    const getItem = vi.fn().mockRejectedValueOnce(new InventoryApiError(404, 'The item is gone.'))
      .mockResolvedValue({ ...bundle, components: [{ component_item_id: 2, quantity: '3' }] })
    fake.api.getItem = getItem
    const { wrapper } = await mountView(fake, { catalogOnly: true })

    await wrapper.get('[data-testid="edit-item-8"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="item-form"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('The item is gone.')
    await wrapper.get('[data-testid="edit-item-8"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="item-form"]').trigger('submit')
    await flushPromises()
    expect(fake.updateItem).toHaveBeenCalledWith('acme', 8,
      expect.objectContaining({ components: [{ component_item_id: 2, quantity: '3' }] }), undefined)
  })
})
