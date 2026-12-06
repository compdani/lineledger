// @vitest-environment happy-dom
import { chooseCombo, comboValue, openCombo } from '@/components/ui/comboTestUtils'
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import PurchaseOrdersView from '@/views/PurchaseOrdersView.vue'
import VendorCreditsView from '@/views/VendorCreditsView.vue'
import type { AccountSummary } from '@/accounting/api'
import type { ContactRecord } from '@/contacts/api'
import type { DocumentsApi, PurchaseOrderResult, VendorCreditResult } from '@/documents/api'
import { en } from '@/i18n/en'
import type { ReferenceListsApi } from '@/reference/api'

function account(id: number, code: string, name: string, type = 'expense'): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype: type === 'expense' ? 'expense' : 'bank',
    normal_balance: type === 'expense' ? 'debit' : 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function vendor(id: number, name: string, defaults: Partial<ContactRecord> = {}): ContactRecord {
  return {
    id,
    display_name: name,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: false,
    is_vendor: true,
    is_employee: false,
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
    currency_code: '',
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
    ...defaults,
  }
}

const taxCodes = [
  { id: 8, code: 'HST', name: 'HST 13%', rate: '13', applies_to: 'both', is_active: true },
  { id: 9, code: 'SALE', name: 'Sale only', rate: '5', applies_to: 'sale_only', is_active: true },
  { id: 11, code: 'USE', name: 'Use tax', rate: '2', applies_to: 'purchase_only', is_active: true },
  { id: 10, code: 'OLD', name: 'Retired purchase tax', rate: '7', applies_to: 'purchase_only', is_active: false },
]

const order: PurchaseOrderResult = {
  id: 7,
  contact_id: 4,
  po_no: 'PO-000007',
  po_date: '2026-01-05',
  expected_date: '',
  status: 'partial',
  subtotal_cents: 100000,
  tax_cents: 0,
  total_cents: 100000,
  memo: '',
  vendor_message: '',
  ship_to: '',
  lines: [
    {
      id: 11,
      account_id: 5,
      description: 'Widget',
      quantity: '10.0000',
      unit_price_cents: 10000,
      line_subtotal_cents: 100000,
      line_tax_cents: 0,
      secondary_tax_cents: 0,
      line_total_cents: 100000,
      line_order: 0,
      qty_billed: '4.0000',
      qty_backordered: '6.0000',
    },
  ],
  updated: '2026-01-05 00:00:00.000Z',
}

const credit: VendorCreditResult = {
  id: 9,
  contact_id: 4,
  vendor_credit_no: 'VC-000009',
  vendor_credit_date: '2026-01-12',
  status: 'draft',
  subtotal_cents: 10000,
  tax_cents: 0,
  total_cents: 10000,
  memo: '',
  vendor_message: '',
  lines: [
    {
      id: 21,
      account_id: 5,
      description: 'Return',
      quantity: '2.0000',
      unit_price_cents: 5000,
      line_subtotal_cents: 10000,
      line_tax_cents: 0,
      secondary_tax_cents: 0,
      line_total_cents: 10000,
      line_order: 0,
    },
  ],
  updated: '2026-01-12 00:00:00.000Z',
}

function makeFake() {
  const listPurchaseOrders = vi.fn(async () => ({ items: [order], meta: { page: 1, per_page: 25, total: 26, total_pages: 2 } }))
  const getPurchaseOrder = vi.fn(async () => order)
  const createPurchaseOrder = vi.fn(async () => order)
  const updatePurchaseOrder = vi.fn(async () => order)
  const receivePurchaseOrder = vi.fn(async () => ({
    id: 30,
    bill_no: 'BILL-000030',
    status: 'draft',
    lines: [],
  }))
  const runPurchaseOrderAction = vi.fn(async () => ({ ...order, status: 'cancelled' }))
  const deletePurchaseOrder = vi.fn(async () => undefined)
  const listVendorCredits = vi.fn(async () => ({ items: [credit], meta: { page: 1, per_page: 25, total: 26, total_pages: 2 } }))
  const getVendorCredit = vi.fn(async () => credit)
  const createVendorCredit = vi.fn(async () => credit)
  const updateVendorCredit = vi.fn(async () => credit)
  const runVendorCreditAction = vi.fn(async (_slug: string, _id: number, action: string) => ({
    ...credit,
    status: action === 'post' ? 'posted' : 'void',
  }))
  const deleteVendorCredit = vi.fn(async () => undefined)
  const api = {
    listPurchaseOrders,
    getPurchaseOrder,
    createPurchaseOrder,
    updatePurchaseOrder,
    receivePurchaseOrder,
    runPurchaseOrderAction,
    deletePurchaseOrder,
    listVendorCredits,
    getVendorCredit,
    createVendorCredit,
    updateVendorCredit,
    runVendorCreditAction,
    deleteVendorCredit,
  } as unknown as DocumentsApi
  return {
    api,
    listPurchaseOrders,
    receivePurchaseOrder,
    listVendorCredits,
    runVendorCreditAction,
    contacts: {
      listContacts: vi.fn(async () => ({
        items: [vendor(4, 'Acme Supply', { default_terms_id: 3, default_tax_code_id: 8 })],
        next_after: null,
      })),
    },
    accounts: {
      listAllAccounts: vi.fn(async () => [account(5, '5000', 'Supplies')]),
    },
    references: {
      get: vi.fn(async (_slug: string, kind: string) => {
        if (kind === 'tax-codes') return { kind, items: taxCodes }
        if (kind === 'payment-terms') return { kind, items: [{ id: 3, name: 'Net 30', is_active: true }] }
        return { kind, items: [] }
      }),
    } as unknown as Pick<ReferenceListsApi, 'get'>,
  }
}

async function mountPurchase(fake: ReturnType<typeof makeFake>, path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/purchase-orders', name: 'purchase-orders', component: PurchaseOrdersView },
      { path: '/:company/purchase-orders/create', name: 'purchase-orders-create', component: PurchaseOrdersView },
      { path: '/:company/purchase-orders/:id', name: 'purchase-orders-show', component: PurchaseOrdersView },
      { path: '/:company/purchase-orders/:id/edit', name: 'purchase-orders-edit', component: PurchaseOrdersView },
      { path: '/:company/purchases/bills', name: 'purchases-bills', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(PurchaseOrdersView, {
    props: {
      api: fake.api,
      contacts: fake.contacts,
      accounts: fake.accounts,
      references: fake.references,
    },
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
    },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

async function mountCredit(fake: ReturnType<typeof makeFake>, path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/vendor-credits', name: 'vendor-credits', component: VendorCreditsView },
      { path: '/:company/vendor-credits/create', name: 'vendor-credits-create', component: VendorCreditsView },
      { path: '/:company/vendor-credits/:id', name: 'vendor-credits-show', component: VendorCreditsView },
      { path: '/:company/vendor-credits/:id/edit', name: 'vendor-credits-edit', component: VendorCreditsView },
    ],
  })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(VendorCreditsView, {
    props: {
      api: fake.api,
      contacts: fake.contacts,
      accounts: fake.accounts,
      references: fake.references,
    },
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
    },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('PurchaseOrdersView', () => {
  it('lists purchase orders with their status and total', async () => {
    const fake = makeFake()
    const { wrapper } = await mountPurchase(fake, '/acme/purchase-orders')
    expect(fake.listPurchaseOrders).toHaveBeenCalledWith('acme', undefined, {
      q: undefined,
      page: 1,
      per_page: 25,
    })
    const row = wrapper.get('[data-testid="purchase-order-row"]').text()
    expect(row).toContain('PO-000007')
    expect(row).toContain('Acme Supply')
    expect(row).toContain('Partial')
    expect(row).toContain('1,000.00')
  })

  it('shows related bills with their draft status and own total', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.getPurchaseOrder).mockResolvedValueOnce({
      ...order, bills: [{ id: 30, bill_no: 'BILL-/2', bill_date: '2026-08-10', total_cents: 12345, status: 'draft' }],
    })
    const { wrapper } = await mountPurchase(fake, '/acme/purchase-orders/7')
    const row = wrapper.get('[data-testid="linked-bill-row"]')
    expect(row.get('a').attributes('href')).toBe('/acme/purchases/bills/30')
    expect(row.findAll('td').map((cell) => cell.text())).toEqual(['BILL-/2', '2026-08-10', '123.45', 'Draft'])
  })

  it('keeps Create bill outside the open order’s secondary actions menu', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.getPurchaseOrder).mockResolvedValueOnce({ ...order, status: 'open' })
    const { wrapper } = await mountPurchase(fake, '/acme/purchase-orders/7')
    const menu = wrapper.get('[data-testid="purchase-order-actions-menu"]')
    const trigger = menu.get('button')
    const create = '[data-testid="receive-purchase-order"]'
    const edit = '[data-testid="edit-purchase-order"]'
    expect(wrapper.find(create).exists()).toBe(true)
    expect(menu.find(create).exists()).toBe(false)
    expect(wrapper.find(edit).exists()).toBe(false)

    await trigger.trigger('click')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    expect(menu.text()).toContain('Print PDF')
    expect(menu.get(edit).attributes('href')).toBe('/acme/purchase-orders/7/edit')
    expect(menu.find('[data-testid="delete-purchase-order"]').exists()).toBe(true)
    await menu.get('[data-testid="cancel-purchase-order"]').trigger('click')
    await flushPromises()
    expect(fake.api.runPurchaseOrderAction).toHaveBeenCalledWith('acme', 7, 'cancel')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find(create).exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows the received, billed, and backordered quantities and creates a draft bill', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountPurchase(fake, '/acme/purchase-orders/7')
    expect(wrapper.get('[data-testid="purchase-order-detail"]').text()).toContain('4.0000')
    await wrapper.get('[data-testid="receive-purchase-order"]').trigger('click')
    await wrapper.get('[data-testid="confirm-receive"]').trigger('click')
    await flushPromises()
    expect(fake.receivePurchaseOrder).toHaveBeenCalledWith('acme', 7, [{ line_id: 11, quantity: '6' }])
    expect(router.currentRoute.value.name).toBe('purchases-bills')
  })
})

it.each([
  ['purchase-order', '/acme/purchase-orders', mountPurchase, 'listPurchaseOrders'],
  ['vendor-credit', '/acme/vendor-credits', mountCredit, 'listVendorCredits'],
] as const)('updates %s search as the user types', async (prefix, path, mountPage, list) => {
  const fake = makeFake()
  const { wrapper } = await mountPage(fake, path)
  vi.useFakeTimers()
  try {
    await wrapper.get(`[data-testid="${prefix}-search"]`).setValue('Paper')
    await vi.advanceTimersByTimeAsync(300)
    const args = fake[list].mock.lastCall as unknown[] | undefined
    expect(args?.[0]).toBe('acme')
    expect(args?.at(-1)).toMatchObject({ q: 'Paper', page: 1 })
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})

it('keeps a purchase-order search when moving to the next page', async () => {
  const fake = makeFake()
  const { wrapper, router } = await mountPurchase(fake, '/acme/purchase-orders?q=Supply')
  await wrapper.get('[data-testid="purchase-order-next"]').trigger('click')
  await flushPromises()
  expect(fake.listPurchaseOrders).toHaveBeenLastCalledWith('acme', undefined, {
    q: 'Supply', page: 2, per_page: 25,
  })
  expect(router.currentRoute.value.query).toEqual({ q: 'Supply', page: '2' })
})

it('keeps a vendor credit status filter when moving to the next page', async () => {
  const fake = makeFake()
  const { wrapper, router } = await mountCredit(fake, '/acme/vendor-credits?status=draft')
  await wrapper.get('[data-testid="vendor-credit-next"]').trigger('click')
  await flushPromises()
  expect(fake.listVendorCredits).toHaveBeenLastCalledWith('acme', {
    q: undefined, status: 'draft', page: 2, per_page: 25,
  })
  expect(router.currentRoute.value.query).toEqual({ status: 'draft', page: '2' })
})

describe('PurchaseOrdersView vendor and account defaults', () => {
  it('does not offer archived vendors', async () => {
    const fake = makeFake()
    const listed = await fake.contacts.listContacts()
    const archived = { ...listed.items[0], id: 5, display_name: 'Archived Supply', active: false }
    fake.contacts.listContacts.mockResolvedValue({ ...listed, items: [...listed.items, archived] })
    for (const [mount, path, id] of [
      [mountPurchase, '/acme/purchase-orders/create', 'purchase-order-vendor'],
      [mountCredit, '/acme/vendor-credits/create', 'vendor-credit-vendor'],
    ] as const) {
      const { wrapper } = await mount(fake, path)
      const options = (await openCombo(wrapper.get(`[data-testid="${id}"]`))).text()
      expect(options).toContain('Acme Supply')
      expect(options).not.toContain('Archived Supply')
    }
  })

  it.each([
    ['purchase-order', '/acme/purchase-orders/create', mountPurchase],
    ['vendor-credit', '/acme/vendor-credits/create', mountCredit],
  ] as const)('tabs from the last dimension to the next %s line', async (prefix, path, mountPage) => {
    const { wrapper } = await mountPage(makeFake(), path)
    document.body.append(wrapper.element)
    await wrapper.get(`[data-testid="${prefix}-line-location"]`).trigger('keydown', { key: 'Tab' })
    const options = wrapper.findAll(`[data-testid="${prefix}-line-item"]`)
    expect(options).toHaveLength(2)
    expect(document.activeElement).toBe(options[1]!.element)
    wrapper.unmount()
  })

  it('creates a typed vendor from the purchase-order picker', async () => {
    const fake = makeFake()
    const { wrapper } = await mountPurchase(fake, '/acme/purchase-orders/create')
    const vendor = wrapper.get('[data-testid="purchase-order-vendor"]')
    await chooseCombo(vendor, 4)
    await vendor.setValue('Fresh Supply')
    await vendor.trigger('keydown', { key: 'Enter' })
    await chooseCombo(wrapper.get('[data-testid="purchase-order-line-account"]'), 5)
    await wrapper.get('[data-testid="purchase-order-line-description"]').setValue('Paper')
    await wrapper.get('[data-testid="purchase-order-line-unit-price"]').setValue('10')
    await wrapper.get('[data-testid="purchase-order-form"]').trigger('submit')
    await flushPromises()
    const call = vi.mocked(fake.api.createPurchaseOrder).mock.calls[0]
    expect(call?.[0]).toBe('acme')
    expect(call?.[1]).toMatchObject({ contact_id: 0, new_contact_name: 'Fresh Supply' })
  })

  it('creates a typed vendor from the vendor-credit picker', async () => {
    const fake = makeFake()
    const { wrapper } = await mountCredit(fake, '/acme/vendor-credits/create')
    const vendor = wrapper.get('[data-testid="vendor-credit-vendor"]')
    await chooseCombo(vendor, 4)
    await vendor.setValue('Fresh Supply')
    await vendor.trigger('keydown', { key: 'Enter' })
    await chooseCombo(wrapper.get('[data-testid="vendor-credit-line-account"]'), 5)
    await wrapper.get('[data-testid="vendor-credit-line-description"]').setValue('Paper')
    await wrapper.get('[data-testid="vendor-credit-line-unit-price"]').setValue('10')
    await wrapper.get('[data-testid="vendor-credit-form"]').trigger('submit')
    await flushPromises()
    const call = vi.mocked(fake.api.createVendorCredit).mock.calls[0]
    expect(call?.[0]).toBe('acme')
    expect(call?.[1]).toMatchObject({ contact_id: 0, new_contact_name: 'Fresh Supply' })
  })

  it('applies vendor terms and default purchase tax to blank lines', async () => {
    const fake = makeFake()
    const { wrapper } = await mountPurchase(fake, '/acme/purchase-orders/create')
    await wrapper.get('[data-testid="purchase-order-line-unit-price"]').setValue('100.00')
    await chooseCombo(wrapper.get('[data-testid="purchase-order-vendor"]'), '4')
    await flushPromises()

    expect((wrapper.get('[data-testid="purchase-order-terms"]').element as HTMLSelectElement).value).toBe('3')
    expect(comboValue(wrapper.get('[data-testid="purchase-order-line-tax"]'))).toBe('8')
    expect(wrapper.get('[data-testid="purchase-order-tax"]').text()).toContain('13.00')
  })

  it('fills a blank line tax from the account default only when purchase-usable', async () => {
    const fake = makeFake()
    fake.accounts.listAllAccounts.mockImplementation(async () => [
      { ...account(6, '5010', 'Office supplies'), default_tax_code_id: 8 },
      { ...account(7, '5020', 'Sale-only default'), default_tax_code_id: 9 },
      { ...account(9, '5040', 'Other default'), default_tax_code_id: 11 },
      { ...account(8, '5030', 'Retired default'), default_tax_code_id: 10 },
    ])
    const { wrapper } = await mountPurchase(fake, '/acme/purchase-orders/create')

    await chooseCombo(wrapper.get('[data-testid="purchase-order-line-account"]'), '6')
    await flushPromises()
    expect(comboValue(wrapper.get('[data-testid="purchase-order-line-tax"]'))).toBe('8')

    // A tax already chosen stays.
    await chooseCombo(wrapper.get('[data-testid="purchase-order-line-account"]'), '9')
    expect(comboValue(wrapper.get('[data-testid="purchase-order-line-tax"]'))).toBe('8')

    await wrapper.get('[data-testid="add-purchase-order-line"]').trigger('click')
    const accountsSelect = wrapper.findAll('[data-testid="purchase-order-line-account"]')
    await chooseCombo(accountsSelect[1], '7')
    expect(comboValue(wrapper.findAll('[data-testid="purchase-order-line-tax"]')[1])).toBe('')

    await chooseCombo(accountsSelect[1], '8')
    expect(comboValue(wrapper.findAll('[data-testid="purchase-order-line-tax"]')[1])).toBe('')
  })
})

describe('VendorCreditsView', () => {
  it('fills a vendor credit line tax from the account only while it is blank', async () => {
    const fake = makeFake()
    fake.accounts.listAllAccounts.mockImplementation(async () => [
      { ...account(6, '5010', 'Office supplies'), default_tax_code_id: 8 },
      { ...account(7, '5020', 'Other default'), default_tax_code_id: 11 },
      { ...account(8, '5030', 'Retired default'), default_tax_code_id: 10 },
    ])
    const { wrapper } = await mountCredit(fake, '/acme/vendor-credits/create')
    const tax = () => comboValue(wrapper.get('[data-testid="vendor-credit-line-tax"]'))
    const line = wrapper.get('[data-testid="vendor-credit-line-account"]')
    await chooseCombo(line, '8')
    expect(tax()).not.toBe('10')
    await chooseCombo(line, '6')
    expect(tax()).toBe('8')
    await chooseCombo(line, '7')
    expect(tax()).toBe('8')
  })

  it('applies the vendor default purchase tax to blank vendor-credit lines', async () => {
    const fake = makeFake()
    const { wrapper } = await mountCredit(fake, '/acme/vendor-credits/create')
    await wrapper.get('[data-testid="vendor-credit-line-unit-price"]').setValue('100.00')
    await chooseCombo(wrapper.get('[data-testid="vendor-credit-vendor"]'), '4')
    await flushPromises()

    expect(comboValue(wrapper.get('[data-testid="vendor-credit-line-tax"]'))).toBe('8')
    expect(wrapper.get('[data-testid="vendor-credit-total"]').text()).toContain('113.00')
  })

  it('lists vendor credits and posts a draft', async () => {
    const fake = makeFake()
    const { wrapper } = await mountCredit(fake, '/acme/vendor-credits')
    const row = wrapper.get('[data-testid="vendor-credit-row"]').text()
    expect(row).toContain('VC-000009')
    expect(row).toContain('100.00')

    const show = await mountCredit(fake, '/acme/vendor-credits/9')
    await show.wrapper.get('[data-testid="post-vendor-credit"]').trigger('click')
    await flushPromises()
    expect(fake.runVendorCreditAction).toHaveBeenCalledWith('acme', 9, 'post')
    expect(show.wrapper.get('[data-testid="vendor-credit-status"]').text()).toContain('Posted')
  })
})
