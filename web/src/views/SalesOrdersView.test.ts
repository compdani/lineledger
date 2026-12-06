// @vitest-environment happy-dom
import { comboLabels, selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString, type AccountSummary } from '@/accounting/api'
import type { ContactRecord } from '@/contacts/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import {
  SalesOrdersApiError,
  type FulfillmentLine,
  type LeaseCredentials,
  type SalesOrderDetail,
  type SalesOrderWritePayload,
  type SalesOrdersApi,
} from '@/salesOrders/api'
import SalesOrdersView from './SalesOrdersView.vue'

afterEach(() => {
  vi.clearAllMocks()
  vi.restoreAllMocks()
})

function account(id: number, code: string, name: string, type = 'income', subtype = 'income'): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: type === 'asset' || type === 'expense' ? 'debit' : 'credit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function contact(id: number, name: string, employee = false): ContactRecord {
  return {
    id,
    display_name: name,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: !employee,
    is_vendor: false,
    is_employee: employee,
    billing_line1: '',
    billing_line2: '',
    billing_city: '',
    billing_region: '',
    billing_postal_code: '',
    billing_country: '',
    shipping_line1: '',
    shipping_line2: '',
    shipping_city: '',
    shipping_region: '',
    shipping_postal_code: '',
    shipping_country: '',
    notes: '',
    active: true,
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function order(overrides: Partial<SalesOrderDetail> = {}): SalesOrderDetail {
  return {
    id: 12,
    record_id: 'rec_order_12',
    order_no: 'SO-000012',
    contact_id: 4,
    contact_name: 'Acme Corp',
    order_date: '2026-05-06',
    expected_date: '2026-05-20',
    terms_id: 2,
    terms_name: 'Net 30',
    status: 'open',
    stored_status: 'open',
    subtotal_cents: 20000,
    tax_cents: 1000,
    total_cents: 21000,
    memo: 'May order',
    customer_message: 'Thank you',
    updated: '2026-05-06 00:00:00.000Z',
    lines: [
      {
        id: 11,
        account_id: 5,
        description: 'Consulting',
        quantity: '2.0000',
        qty_invoiced: '0.0000',
        qty_backordered: '2.0000',
        unit_price_cents: 10000,
        line_discount_cents: 0,
        line_discount_pct: '',
        tax_code_id: 7,
        line_subtotal_cents: 20000,
        line_tax_cents: 1000,
        secondary_tax_cents: 0,
        line_total_cents: 21000,
      },
    ],
    invoices: [],
    ...overrides,
  }
}

function fakeLocks(): EditLocksApi {
  return {
    acquire: vi.fn(async () => ({ acquired: true, token: 'tok', version: '11', noun: 'sales order' })),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '11' })),
    release: vi.fn(async () => undefined),
  }
}

function makeFake(detail = order()) {
  const listSalesOrders = vi.fn(async () => ({
    items: [
      { ...detail, id: 12, status: 'open' },
      { ...detail, id: 13, record_id: 'rec_order_13', order_no: 'SO-000013', status: 'closed', total_cents: 30000 },
    ],
  }))
  const getSalesOrder = vi.fn(async (_slug: string, id: number) => ({ ...detail, id }))
  const createSalesOrder = vi.fn(async (_slug: string, payload: SalesOrderWritePayload) => ({
    ...detail,
    id: 99,
    order_no: payload.order_no ?? 'SO-000099',
  }))
  const updateSalesOrder = vi.fn(async (_slug: string, id: number, _payload: SalesOrderWritePayload, _lease?: LeaseCredentials) => ({
    ...detail,
    id,
  }))
  const fulfillSalesOrder = vi.fn(async (_slug: string, id: number, _lines: FulfillmentLine[], _lease?: LeaseCredentials) => ({
    ...detail,
    id,
    status: 'partial',
    lines: [{ ...detail.lines[0], qty_invoiced: '1.5000', qty_backordered: '0.5000' }],
    invoices: [{ id: 60, invoice_no: 'INV-000060', invoice_date: '2026-05-07', total_cents: 15750, status: 'draft' }],
  }))
  const cancelSalesOrder = vi.fn(async (_slug: string, id: number, _lease?: LeaseCredentials) => ({
    ...detail,
    id,
    status: 'cancelled',
    stored_status: 'cancelled',
  }))
  const api = {
    listSalesOrders,
    getSalesOrder,
    createSalesOrder,
    updateSalesOrder,
    deleteSalesOrder: vi.fn(async () => undefined),
    fulfillSalesOrder,
    cancelSalesOrder,
  } as unknown as SalesOrdersApi
  const contacts = {
    listContacts: vi.fn(async () => ({
      items: [contact(4, 'Acme Corp'), contact(9, 'Sam Seller', true)],
      next_after: null,
    })),
  }
  const accounts = {
    listAllAccounts: vi.fn(async () => [account(5, '4000', 'Sales')]),
  }
  const catalog = {
    listAllItems: vi.fn(async () => [
      {
        id: 21,
        name: 'Consulting',
        description: 'Advisory work',
        sku: 'CONSULT',
        item_category_id: 0,
        type: 'service' as const,
        track_inventory: false,
        income_account_id: 5,
        expense_account_id: 0,
        inventory_asset_account_id: 0,
        cogs_account_id: 0,
        default_price_cents: 10000,
        reorder_point: '0',
        qty_on_hand: '0',
        avg_cost_cents: 0,
        active: true,
        default_tax_code_id: 7,
        created: '2026-01-01 00:00:00.000Z',
        updated: '2026-01-01 00:00:00.000Z',
      },
    ]),
  }
  const lists = {
    get: vi.fn(async (_slug: string, kind: string) => {
      if (kind === 'tax-codes') {
        return { kind: 'tax-codes' as const, items: [{ id: 7, record_id: 'tc_7', code: 'GST', name: 'GST 5%', rate: '5', agency_id: 1, applies_to: 'both', is_recoverable: true, is_active: true }] }
      }
      if (kind === 'payment-terms') {
        return { kind: 'payment-terms' as const, items: [{ id: 2, record_id: 'term_2', name: 'Net 30', days: 30, is_active: true }] }
      }
      return { kind: kind as never, items: [] }
    }),
  }
  return { api, contacts, accounts, catalog, lists, listSalesOrders, getSalesOrder, createSalesOrder, updateSalesOrder, fulfillSalesOrder, cancelSalesOrder }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/sales-orders', locks?: EditLocksApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/sales-orders', name: 'sales-orders', component: SalesOrdersView },
      { path: '/:company/sales-orders/create', name: 'sales-orders-create', component: SalesOrdersView },
      { path: '/:company/sales-orders/:id', name: 'sales-orders-show', component: SalesOrdersView },
      { path: '/:company/sales-orders/:id/edit', name: 'sales-orders-edit', component: SalesOrdersView },
      { path: '/:company/sales/invoices', name: 'sales-invoices', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(SalesOrdersView, {
    props: {
      api: fake.api,
      contacts: fake.contacts as never,
      accounts: fake.accounts,
      catalog: fake.catalog as never,
      lists: fake.lists as never,
      ...(locks ? { locks } : {}),
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('SalesOrdersView', () => {
  it('lists sales orders with customer, expected date, total, and effective status', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    const table = wrapper.get('[data-testid="sales-order-table"]').text()
    expect(table).toContain('SO-000012')
    expect(table).toContain('Acme Corp')
    expect(table).toContain('2026-05-20')
    expect(table).toContain('210.00')
    expect(wrapper.get('[data-testid="sales-order-status-12"]').text()).toBe('Open')
    expect(wrapper.get('[data-testid="sales-order-status-13"]').text()).toBe('Closed')
  })

  it('creates a sales order with a discounted and taxed line', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/sales-orders/create')

    await wrapper.get('[data-testid="sales-order-number"]').setValue('SO-100')
    await selectCombo(wrapper.get('[data-testid="sales-order-customer"]'), '4')
    await selectCombo(wrapper.get('[data-testid="sales-order-line-account"]'), '5')
    await wrapper.get('[data-testid="sales-order-line-description"]').setValue('Discounted service')
    await wrapper.get('[data-testid="sales-order-line-quantity"]').setValue('2')
    await wrapper.get('[data-testid="sales-order-line-unit-price"]').setValue('100.00')
    await wrapper.get('[data-testid="sales-order-line-discount"]').setValue('10')
    await selectCombo(wrapper.get('[data-testid="sales-order-line-tax"]'), '7')
    await flushPromises()

    expect(wrapper.get('[data-testid="sales-order-subtotal"]').text()).toBe('180.00')
    expect(wrapper.get('[data-testid="sales-order-tax"]').text()).toBe('9.00')
    expect(wrapper.get('[data-testid="sales-order-total"]').text()).toBe('189.00')

    await wrapper.get('[data-testid="sales-order-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createSalesOrder).toHaveBeenCalledWith('acme', {
      contact_id: 4,
      order_no: 'SO-100',
      order_date: todayDateString(),
      memo: '',
      customer_message: '',
      customer_po: '',
      ship_date: '',
      ship_via: '',
      fob: '',
      tracking_no: '',
      lines: [
        {
          account_id: 5,
          description: 'Discounted service',
          quantity: '2',
          unit_price_cents: 10000,
          tax_code_id: 7,
          line_discount_pct: '10',
        },
      ],
    })
  })

  it('edits with a lease and sends the lease headers', async () => {
    const fake = makeFake()
    const locks = fakeLocks()
    const { wrapper } = await mountView(fake, '/acme/sales-orders/12/edit', locks)
    await flushPromises()

    expect(locks.acquire).toHaveBeenCalledWith('acme', 'sales_orders', 'rec_order_12', false)
    await wrapper.get('[data-testid="sales-order-line-unit-price"]').setValue('125.00')
    await wrapper.get('[data-testid="sales-order-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.updateSalesOrder).toHaveBeenCalledTimes(1)
    const [, id, payload, lease] = fake.updateSalesOrder.mock.calls[0]
    expect(id).toBe(12)
    expect(payload.lines[0].unit_price_cents).toBe(12500)
    expect(lease).toEqual({ token: 'tok', version: '11' })
  })

  it('fulfils a partial quantity into a draft invoice under a lease', async () => {
    const fake = makeFake()
    const locks = fakeLocks()
    const { wrapper } = await mountView(fake, '/acme/sales-orders/12', locks)
    await flushPromises()

    await wrapper.get('[data-testid="sales-order-fulfill"]').trigger('click')
    await flushPromises()
    const qty = wrapper.get('[data-testid="sales-order-fulfill-qty-11"]')
    expect((qty.element as HTMLInputElement).value).toBe('2')
    await qty.setValue('1.5')
    await wrapper.get('[data-testid="sales-order-fulfill-submit"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.fulfillSalesOrder).toHaveBeenCalledWith('acme', 12, [{ line_id: 11, quantity: '1.5' }], {
      token: 'tok',
      version: '11',
    })
    expect(wrapper.text()).toContain('INV-000060')
    expect(wrapper.get('[data-testid="sales-order-show-status"]').text()).toBe('Partial')
  })

  it('cancels an open order under a lease', async () => {
    const fake = makeFake()
    const locks = fakeLocks()
    vi.stubGlobal('confirm', vi.fn(() => true))
    const { wrapper } = await mountView(fake, '/acme/sales-orders/12', locks)
    await flushPromises()

    await wrapper.get('[data-testid="sales-order-actions-menu"]').trigger('click')
    await wrapper.get('[data-testid="sales-order-cancel"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.cancelSalesOrder).toHaveBeenCalledWith('acme', 12, { token: 'tok', version: '11' })
    expect(wrapper.get('[data-testid="sales-order-show-status"]').text()).toBe('Cancelled')
  })

  it('shows server validation errors on a rejected save', async () => {
    const fake = makeFake()
    fake.createSalesOrder.mockRejectedValueOnce(
      new SalesOrdersApiError(422, 'The order no has already been taken.', {
        message: 'The given data was invalid.',
        errors: { document: ['The order no has already been taken.'] },
      }),
    )
    const { wrapper } = await mountView(fake, '/acme/sales-orders/create')

    await selectCombo(wrapper.get('[data-testid="sales-order-customer"]'), '4')
    await selectCombo(wrapper.get('[data-testid="sales-order-line-account"]'), '5')
    await wrapper.get('[data-testid="sales-order-line-unit-price"]').setValue('10.00')
    await wrapper.get('[data-testid="sales-order-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('The order no has already been taken.')
  })
  it('offers active catalog items and blocks saving when a required picker fails', async () => {
    const fake = makeFake()
    const [row] = await fake.catalog.listAllItems()
    fake.catalog.listAllItems.mockResolvedValue([row, { ...row, id: 22, name: 'Retired', active: false }])
    let { wrapper } = await mountView(fake, '/acme/sales-orders/create')
    const options = () => comboLabels(wrapper.get('[data-testid="sales-order-line-item"]'))
    expect(await options()).toContain('Consulting')
    expect(await options()).not.toContain('Retired')

    const picker = makeFake()
    picker.catalog = undefined as never
    const base = picker.lists.get.getMockImplementation()!
    picker.lists.get.mockImplementation(async (slug, kind) => kind === 'items'
      ? { kind: 'items' as never, items: [{ ...row, id: 33, name: 'Picker item' }] as never } : base(slug, kind))
    wrapper = (await mountView(picker, '/acme/sales-orders/create')).wrapper
    expect(await options()).toContain('Picker item')
    picker.accounts.listAllAccounts.mockRejectedValue(new Error('Not allowed.'))
    wrapper = (await mountView(picker, '/acme/sales-orders/create')).wrapper
    expect(wrapper.text()).toContain('Not allowed.')
    await wrapper.get('[data-testid="sales-order-form"]').trigger('submit')
    expect(picker.api.createSalesOrder).not.toHaveBeenCalled()
  })
})
