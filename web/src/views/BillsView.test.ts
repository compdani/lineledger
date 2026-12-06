// @vitest-environment happy-dom
import { chooseCombo, comboValue, openCombo } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString, type AccountSummary } from '@/accounting/api'
import BillsView from '@/views/BillsView.vue'
import type { ContactRecord } from '@/contacts/api'
import type { BillSummary, DocumentsApi } from '@/documents/api'
import { en } from '@/i18n/en'

afterEach(() => {
  vi.clearAllMocks()
})

function account(
  id: number,
  code: string,
  name: string,
  type = 'asset',
  subtype = 'bank',
): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function contact(id: number, name: string): ContactRecord {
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
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function bill(overrides: Partial<BillSummary> = {}): BillSummary {
  return {
    id: 1,
    contact_id: 4,
    contact_name: 'Paper Company',
    bill_type: 'vendor',
    bill_no: 'BILL-000001',
    vendor_reference: 'V-100',
    bill_date: '2026-02-01',
    due_date: '2026-02-28',
    status: 'draft',
    subtotal_cents: 50000,
    tax_cents: 6500,
    total_cents: 56500,
    amount_paid_cents: 0,
    memo: '',
    updated: '2026-02-01 00:00:00.000Z',
    ...overrides,
  }
}

const DRAFT = bill({ id: 1, bill_no: 'BILL-000001', status: 'draft' })
const POSTED = bill({ id: 2, bill_no: 'BILL-000002', status: 'posted', amount_paid_cents: 0 })
const VOIDED = bill({ id: 3, bill_no: 'BILL-000003', status: 'voided' })

const taxCodesApi = {
  get: vi.fn(async (_slug: string, kind: string) => ({
    kind,
    items: kind === 'tax-codes' ? [
      { id: 7, code: 'P1', name: 'First', rate: '5', applies_to: 'purchase_only', is_active: true },
      { id: 8, code: 'P2', name: 'Second', rate: '10', applies_to: 'both', is_active: true },
      { id: 9, code: 'S1', name: 'Sales', rate: '7', applies_to: 'sale_only', is_active: true },
      { id: 10, code: 'P3', name: 'Inactive', rate: '7', applies_to: 'purchase_only', is_active: false },
    ] : kind === 'items' ? [
      { id: 21, name: 'Parts', default_tax_code_id: 9, default_secondary_tax_code_id: 7, default_price_cents: 1000 },
      { id: 22, name: 'No purchase default', default_tax_code_id: 9, default_secondary_tax_code_id: 10, default_price_cents: 1000 },
    ] : [],
  })),
}

function makeFake(bills: BillSummary[] = [DRAFT, POSTED, VOIDED]) {
  const listBills = vi.fn(async (): Promise<{ items: BillSummary[]; home_currency_code?: string }> => ({ items: bills }))
  const createBill = vi.fn(async (_slug: string, payload: { bill_no?: string }) => ({
    ...bill({ id: 99, bill_no: payload.bill_no ?? 'BILL-000099' }),
    contact_id: 4,
    lines: [],
  }))
  const runBillAction = vi.fn(async (_slug: string, id: number, action: string) => ({
    ...bill({ id, status: action === 'post' ? 'posted' : 'voided' }),
    contact_id: 4,
    lines: [],
  }))
  const createBillPayment = vi.fn(async () => ({
    id: 21,
    contact_id: 4,
    payment_type: 'bill_payment',
    payment_no: 'PAY-000021',
    payment_date: todayDateString(),
    paid_from_account_id: 1,
    reference: '',
    amount_cents: 56500,
    memo: '',
    status: 'draft',
    applications: [{ bill_id: 2, amount_cents: 56500 }],
    updated: '2026-02-01 00:00:00.000Z',
  }))
  const runBillPaymentAction = vi.fn(async () => ({
    id: 21,
    contact_id: 4,
    payment_type: 'bill_payment',
    payment_no: 'PAY-000021',
    payment_date: todayDateString(),
    paid_from_account_id: 1,
    reference: '',
    amount_cents: 56500,
    memo: '',
    status: 'posted',
    applications: [{ bill_id: 2, amount_cents: 56500 }],
    updated: '2026-02-01 00:00:00.000Z',
  }))
  const contacts = {
    listContacts: vi.fn(async () => ({
      items: [contact(4, 'Acme Supply'), contact(5, 'Beta Supply')],
      next_after: null,
    })),
  }
  const accounts = {
    listAllAccounts: vi.fn(async (): Promise<AccountSummary[]> => [
      account(1, '1000', 'Chequing'),
      account(5, '5000', 'Supplies', 'expense', 'expense'),
    ]),
  }
  const api = {
    listInvoices: vi.fn(async () => ({ items: [] })),
    createInvoice: vi.fn(),
    runInvoiceAction: vi.fn(),
    createCustomerReceipt: vi.fn(),
    runCustomerReceiptAction: vi.fn(),
    listBills,
    getBill: vi.fn(async () => ({
      ...bill({ id: 2, status: 'draft' }),
      contact_id: 4,
      lines: [{
        id: 1, account_id: 5, description: 'Supplies', quantity: '1', unit_price_cents: 50000,
        line_subtotal_cents: 50000, line_tax_cents: 6500, line_total_cents: 56500, line_order: 1,
      }],
    })),
    billReferenceExists: vi.fn(async () => false),
    getBillOptions: vi.fn(async () => ({
      today: todayDateString(),
      payment_accounts: [
        { id: 1, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank' },
      ],
      payment_methods: [{ id: 2, name: 'Cheque' }],
      company_currency_code: 'CAD',
    })),
    createBill,
    updateBill: vi.fn(async (_slug: string, id: number, payload: { bill_no?: string }) => ({
      ...bill({ id, bill_no: payload.bill_no ?? 'BILL-000002', status: 'draft' }),
      contact_id: 4,
      lines: [],
    })),
    runBillAction,
    createBillPayment,
    runBillPaymentAction,
    reconcileSettled: vi.fn(async () => ({ cents: 300 })),
    getAgingReport: vi.fn(),
  } as unknown as DocumentsApi
  return {
    api,
    contacts,
    accounts,
    listBills,
    createBill,
    updateBill: vi.fn(async (_slug: string, id: number, payload: { bill_no?: string }) => ({
      ...bill({ id, bill_no: payload.bill_no ?? 'BILL-000002', status: 'draft' }),
      contact_id: 4,
      lines: [],
    })),
    runBillAction,
    createBillPayment,
    runBillPaymentAction,
  }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/purchases/bills') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/purchases/bills', name: 'purchases-bills', component: BillsView },
      { path: '/:company/purchases/bills/:id', name: 'purchases-bills-show', component: BillsView },
      { path: '/:company/purchases/bills/create', name: 'purchases-bills-create', component: BillsView },
      { path: '/:company/purchases/bills/:id/edit', name: 'purchases-bills-edit', component: BillsView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(BillsView, {
    props: { api: fake.api, contacts: fake.contacts, accounts: fake.accounts, taxCodesApi: taxCodesApi as never },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper }
}

function dueInDays(days: number): string {
  const parsed = new Date(`${todayDateString()}T00:00:00Z`)
  parsed.setUTCDate(parsed.getUTCDate() + days)
  return parsed.toISOString().slice(0, 10)
}

describe('BillsView', () => {
  it('adds a row on forward Tab from the final editable field and focuses its Item picker', async () => {
    const { wrapper } = await mountView(makeFake(), '/acme/purchases/bills/create')
    document.body.append(wrapper.element)
    const rows = () => wrapper.findAll('[data-testid="bill-line"]')
    const first = wrapper.get('[data-testid="bill-line-item"]')
    await first.trigger('keydown', { key: 'Tab' })
    expect(rows()).toHaveLength(1)

    const last = wrapper.get('[data-testid="bill-line-location"]')
    await last.trigger('keydown', { key: 'Tab', shiftKey: true })
    expect(rows()).toHaveLength(1)
    await last.trigger('keydown', { key: 'Tab' })
    expect(rows()).toHaveLength(2)
    expect(document.activeElement).toBe(rows()[1]!.get('[data-testid="bill-line-item"]').element)
    await last.trigger('keydown', { key: 'Tab' })
    expect(rows()).toHaveLength(2)
    wrapper.unmount()
  })

  it('uses a purchase account default only when the line is blank', async () => {
    const fake = makeFake()
    fake.accounts.listAllAccounts.mockResolvedValue([
      { ...account(5, '5000', 'Supplies', 'expense', 'expense'), default_tax_code_id: 7 },
      { ...account(6, '5001', 'Utilities', 'expense', 'expense'), default_tax_code_id: 8 },
      { ...account(7, '5002', 'Miscellaneous', 'expense', 'expense'), default_tax_code_id: 9 },
    ])
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/create')
    const accountSelect = wrapper.get('[data-testid="bill-line-account"]')
    const tax = wrapper.get<HTMLInputElement>('[data-testid="bill-line-tax-code"]')
    await chooseCombo(accountSelect, '7')
    expect(comboValue(tax)).toBe('')
    await chooseCombo(accountSelect, '5')
    expect(comboValue(tax)).toBe('7')
    await chooseCombo(accountSelect, '6')
    expect(comboValue(tax)).toBe('7')
  })

  it('uses only purchase-usable vendor tax and replaces the item tax pair', async () => {
    const fake = makeFake()
    fake.contacts.listContacts.mockResolvedValueOnce({
      items: [
        { ...contact(4, 'Acme Supply'), default_tax_code_id: 9 },
        { ...contact(5, 'Beta Supply'), default_tax_code_id: 8 },
      ],
      next_after: null,
    })
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/create')
    const vendor = wrapper.get('[data-testid="bill-vendor"]')
    const item = wrapper.get('[data-testid="bill-line-item"]')
    const primary = wrapper.get<HTMLInputElement>('[data-testid="bill-line-tax-code"]')
    const secondary = wrapper.get<HTMLInputElement>('[data-testid="bill-line-secondary-tax-code"]')

    await chooseCombo(vendor, '4')
    expect(comboValue(primary)).toBe('')
    await chooseCombo(vendor, '5')
    expect(comboValue(primary)).toBe('8')
    await chooseCombo(primary, '7')
    await chooseCombo(vendor, '4')
    await chooseCombo(vendor, '5')
    expect(comboValue(primary)).toBe('7')

    await chooseCombo(primary, '8')
    await chooseCombo(secondary, '7')
    await chooseCombo(item, '21')
    expect(comboValue(primary)).toBe('7')
    expect(comboValue(secondary)).toBe('')
    await chooseCombo(item, '22')
    expect(comboValue(primary)).toBe('')
    expect(comboValue(secondary)).toBe('')

    await chooseCombo(wrapper.get('[data-testid="bill-line-account"]'), '5')
    await wrapper.get('[data-testid="save-bill-draft"]').trigger('click')
    await flushPromises()
    expect(fake.createBill.mock.calls[0]?.[1]).toMatchObject({ lines: [{ unit_price_cents: 1000 }] })
    const submitted = fake.createBill.mock.calls[0]?.[1] as { lines?: unknown[] }
    expect(submitted.lines?.[0]).not.toHaveProperty('tax_code_id')
    expect(submitted.lines?.[0]).not.toHaveProperty('secondary_tax_code_id')
  })

  it('applies the latest list search without submitting the form', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    vi.useFakeTimers()
    try {
      const search = wrapper.get('[data-testid="bill-search"]')
      await search.setValue('Acme')
      await vi.advanceTimersByTimeAsync(150)
      await search.setValue('BILL-000002')
      await vi.advanceTimersByTimeAsync(300)
      expect(fake.listBills).toHaveBeenLastCalledWith('acme', expect.objectContaining({ q: 'BILL-000002' }))
      expect(fake.listBills.mock.calls).not.toContainEqual(['acme', expect.objectContaining({ q: 'Acme' })])
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('lists bills with statuses, exact totals, paid, and balance due', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.listBills).toHaveBeenCalledWith('acme', {
      q: undefined,
      status: undefined,
      page: 1,
      per_page: 25,
    })
    const table = wrapper.get('[data-testid="bill-table"]').text()
    expect(table).toContain('BILL-000001')
    expect(table).toContain('V-100')
    expect(wrapper.get('[data-testid="bill-row-1"]').text()).toContain('Paper Company')
    expect(table).toContain('565.00')
    expect(wrapper.get('[data-testid="bill-status-1"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="bill-status-2"]').text()).toBe('Posted')
    expect(wrapper.get('[data-testid="bill-status-3"]').text()).toBe('Void')
    await wrapper.get('[data-testid="bill-actions-1"] > button').trigger('click')
    expect(wrapper.find('[data-testid="post-bill-1"]').exists()).toBe(true)
    await wrapper.get('[data-testid="bill-actions-2"] > button').trigger('click')
    expect(wrapper.find('[data-testid="pay-bill-2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="void-bill-2"]').exists()).toBe(true)
  })

  it('pays a foreign bill in its currency and excludes third-currency accounts', async () => {
    const fake = makeFake([bill({ id: 2, status: 'posted', currency_code: 'USD' })])
    vi.mocked(fake.api.getBillOptions).mockResolvedValue({
      ...await fake.api.getBillOptions('acme'),
      payment_accounts: [
        { ...account(1, '1000', 'CAD Chequing'), currency_code: 'CAD' },
        { ...account(7, '1001', 'USD Chequing'), currency_code: 'USD' },
        { ...account(8, '1002', 'EUR Chequing'), currency_code: 'EUR' },
      ],
    })
    fake.listBills.mockResolvedValue({
      items: [bill({ id: 2, status: 'posted', currency_code: 'USD' })],
      home_currency_code: 'CAD',
    })
    const { wrapper } = await mountView(fake)
    expect(wrapper.get('[data-testid="bill-row-2"]').text()).toContain('565.00 USD')
    await wrapper.get('[data-testid="bill-actions-2"] > button').trigger('click')
    await wrapper.get('[data-testid="pay-bill-2"]').trigger('click')
    const choices = (await openCombo(wrapper.get('[data-testid="payment-account"]'))).text()
    expect(choices).toContain('CAD Chequing')
    expect(choices).toContain('USD Chequing')
    expect(choices).not.toContain('EUR Chequing')
    await (await openCombo(wrapper.get('[data-testid="payment-account"]'))).get('[data-value="7"]').trigger('click')
    await wrapper.get('[data-testid="payment-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createBillPayment).toHaveBeenCalledWith('acme', expect.objectContaining({
      currency_code: 'USD', paid_from_account_id: 7, amount_cents: 56500,
      applications: [{ bill_id: 2, amount_cents: 56500 }],
    }))
    expect(fake.runBillPaymentAction).toHaveBeenCalledWith('acme', 21, 'post')
  })

  it('posts a draft bill and reloads the list', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="bill-actions-1"] > button').trigger('click')
    await wrapper.get('[data-testid="post-bill-1"]').trigger('click')
    await flushPromises()

    expect(fake.runBillAction).toHaveBeenCalledWith('acme', 1, 'post', undefined)
    expect(fake.listBills).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[role="status"]').text()).toContain('BILL-000001')
  })

  it('records and posts a bill payment applied to the chosen bill', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="bill-actions-2"] > button').trigger('click')
    await wrapper.get('[data-testid="pay-bill-2"]').trigger('click')
    await flushPromises()

    const amount = wrapper.get('[data-testid="payment-amount"]').element as HTMLInputElement
    expect(amount.value).toBe('565.00')
    const vendor = wrapper.get('[data-testid="payment-vendor"]')
    expect(vendor.attributes('data-value')).toBe('4')
    const paidFrom = wrapper.get('[data-testid="payment-account"]')
    expect(paidFrom.attributes('data-value')).toBe('1')
    await wrapper.get('[data-testid="payment-method"]').setValue('2')

    await wrapper.get('[data-testid="payment-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createBillPayment).toHaveBeenCalledWith('acme', {
      contact_id: 4,
      payment_date: todayDateString(),
      paid_from_account_id: 1,
      payment_method_id: 2,
      currency_code: 'CAD',
      amount_cents: 56500,
      applications: [{ bill_id: 2, amount_cents: 56500 }],
    })
    expect(fake.runBillPaymentAction).toHaveBeenCalledWith('acme', 21, 'post')
    expect(fake.listBills).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="payment-form"]').exists()).toBe(false)
  })

  it('previews and submits a per-line discount percentage', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-bill"]').trigger('click')
    await flushPromises()
    await chooseCombo(wrapper.get('[data-testid="bill-vendor"]'), '4')
    await chooseCombo(wrapper.get('[data-testid="bill-line-account"]'), '5')
    await wrapper.get('[data-testid="bill-line-description"]').setValue('Paper')
    await wrapper.get('[data-testid="bill-line-quantity"]').setValue('2')
    await wrapper.get('[data-testid="bill-line-unit-price"]').setValue('50.00')
    await wrapper.get('[data-testid="bill-line-discount-pct"]').setValue('10')
    await flushPromises()

    expect(wrapper.get('[data-testid="bill-subtotal"]').text()).toBe('90.00')

    await wrapper.get('[data-testid="save-bill-draft"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.createBill).toHaveBeenCalledWith('acme', expect.objectContaining({
      lines: [
        expect.objectContaining({
          account_id: 5,
          unit_price_cents: 5000,
          line_discount_pct: '10',
          line_tax_cents: 0,
        }),
      ],
    }))
  })

  it.each(['picker', 'manual field'])('creates a typed vendor through the %s in the same save', async (method) => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-bill"]').trigger('click')
    await flushPromises()
    if (method === 'picker') {
      const vendor = wrapper.get('[data-testid="bill-vendor"]')
      await chooseCombo(vendor, 4)
      await vendor.setValue('Fresh Vendor')
      await vendor.trigger('keydown', { key: 'Enter' })
    } else {
      await wrapper.get('[data-testid="bill-new-vendor-start"]').trigger('click')
      await wrapper.get('[data-testid="bill-new-vendor"]').setValue('Fresh Vendor')
    }
    await chooseCombo(wrapper.get('[data-testid="bill-line-account"]'), '5')
    await wrapper.get('[data-testid="bill-line-description"]').setValue('Paper')
    await wrapper.get('[data-testid="bill-line-quantity"]').setValue('1')
    await wrapper.get('[data-testid="bill-line-unit-price"]').setValue('10.00')
    await flushPromises()

    await wrapper.get('[data-testid="save-bill-draft"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.createBill).toHaveBeenCalledWith('acme', expect.objectContaining({
      contact_id: 0,
      new_contact_name: 'Fresh Vendor',
    }))
  })

  it('dismisses the duplicate reference warning without saving', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.billReferenceExists).mockResolvedValue(true)
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/create')
    await chooseCombo(wrapper.get('[data-testid="bill-vendor"]'), 4)
    await wrapper.get('[data-testid="bill-reference"]').setValue('DUP')
    await chooseCombo(wrapper.get('[data-testid="bill-line-account"]'), 5)
    await wrapper.get('[data-testid="bill-line-unit-price"]').setValue('10')
    await wrapper.get('[data-testid="save-bill-draft"]').trigger('click')
    await flushPromises()
    wrapper.get('[data-testid="bill-duplicate-warning"]')
    await wrapper.get('dialog[aria-label="Possible duplicate bill"]').trigger('cancel')
    expect(wrapper.find('[data-testid="bill-duplicate-warning"]').exists()).toBe(false)
    expect(fake.createBill).not.toHaveBeenCalled()
  })

  it.each([
    ['bill-line-tax-code', 'bill-line-tax-override'],
    ['bill-line-secondary-tax-code', 'bill-line-secondary-tax-override'],
  ])('clears a discarded override when reselecting %s', async (taxId, overrideId) => {
    const { wrapper } = await mountView(makeFake(), '/acme/purchases/bills/create')
    const tax = wrapper.get(`[data-testid="${taxId}"]`)
    await chooseCombo(tax, 7)
    await wrapper.get(`[data-testid="${overrideId}"]`).setValue('4.25')
    await chooseCombo(tax, 8)
    await chooseCombo(tax, 7)
    expect(wrapper.get<HTMLInputElement>(`[data-testid="${overrideId}"]`).element.value).toBe('')
  })

  it('reconciles the selected bill through the row menu', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const menu = wrapper.get('[data-testid="bill-actions-2"]')
    await menu.get('button').trigger('click')
    await menu.findAll('button').find((button) => button.text() === 'Close settled balance')!.trigger('click')
    await flushPromises()
    expect(fake.api.reconcileSettled).toHaveBeenCalledWith('acme', 'bills', 2)
    expect(fake.listBills).toHaveBeenCalledTimes(2)
  })

  it('applies the payment vendor memo default and preserves an explicit memo', async () => {
    const fake = makeFake()
    fake.contacts.listContacts.mockResolvedValue({
      items: [
        { ...contact(4, 'Acme Supply'), account_no: 'ACME-4' },
        { ...contact(5, 'Beta Supply'), account_no: 'BETA-5' },
      ],
      next_after: null,
    })
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="bill-actions-2"] > button').trigger('click')
    await wrapper.get('[data-testid="pay-bill-2"]').trigger('click')
    const vendor = wrapper.get('[data-testid="payment-vendor"]')
    const memo = wrapper.get<HTMLInputElement>('[data-testid="payment-memo"]')
    await (await openCombo(vendor)).get('[data-value="5"]').trigger('click')
    expect(memo.element.value).toBe('BETA-5')
    await memo.setValue('Keep this memo')
    await (await openCombo(vendor)).get('[data-value="4"]').trigger('click')
    expect(memo.element.value).toBe('Keep this memo')
    await wrapper.get('dialog[aria-label="Pay bill"]').trigger('cancel')
    expect(wrapper.find('[data-testid="payment-form"]').exists()).toBe(false)
    expect(fake.createBillPayment).not.toHaveBeenCalled()
  })

  it('creates a draft bill with exact integer-cent line totals', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-bill"]').trigger('click')
    await flushPromises()
    await chooseCombo(wrapper.get('[data-testid="bill-vendor"]'), '4')
    await wrapper.get('[data-testid="bill-number"]').setValue('BILL-000099')
    await wrapper.get('[data-testid="bill-reference"]').setValue('V-9')
    await chooseCombo(wrapper.get('[data-testid="bill-line-account"]'), '5')
    await wrapper.get('[data-testid="bill-line-description"]').setValue('Paper')
    await wrapper.get('[data-testid="bill-line-quantity"]').setValue('3')
    await wrapper.get('[data-testid="bill-line-unit-price"]').setValue('12.34')
    await flushPromises()

    expect(wrapper.get('[data-testid="bill-subtotal"]').text()).toBe('37.02')
    expect(wrapper.get('[data-testid="bill-tax"]').text()).toBe('0.00')
    expect(wrapper.get('[data-testid="bill-total"]').text()).toBe('37.02')

    await wrapper.get('[data-testid="save-bill-draft"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.createBill).toHaveBeenCalledWith('acme', {
      contact_id: 4,
      bill_type: 'vendor',
      bill_no: 'BILL-000099',
      vendor_reference: 'V-9',
      bill_date: todayDateString(),
      due_date: dueInDays(30),
      lines: [
        {
          account_id: 5,
          description: 'Paper',
          quantity: '3',
          unit_price_cents: 1234,
          line_tax_cents: 0,
        },
      ],
    })
    expect(fake.listBills).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="bill-form"]').exists()).toBe(false)
  })

  it('requires a server confirmation before voiding a bill', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="bill-actions-2"] > button').trigger('click')
    await wrapper.get('[data-testid="void-bill-2"]').trigger('click')
    expect(wrapper.get('[data-testid="bill-void-confirm"]').text()).toContain('BILL-000002')
    expect(fake.runBillAction).not.toHaveBeenCalled()
    await wrapper.get('dialog[aria-label="Void bill"]').trigger('cancel')
    expect(wrapper.find('[data-testid="bill-void-confirm"]').exists()).toBe(false)
    expect(fake.runBillAction).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="bill-actions-2"] > button').trigger('click')
    await wrapper.get('[data-testid="void-bill-2"]').trigger('click')

    await wrapper.get('[data-testid="bill-void-yes"]').trigger('click')
    await flushPromises()

    expect(fake.runBillAction).toHaveBeenCalledWith('acme', 2, 'void', undefined)
    expect(fake.listBills).toHaveBeenCalledTimes(2)
  })
  it('reconciles and requests void through the bill detail menu', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.getBill).mockResolvedValue({ ...POSTED, contact_id: 4, lines: [] })
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/2')
    const trigger = wrapper.get('[data-testid="bill-detail-actions"] > button')
    await trigger.trigger('click')
    await wrapper.get('[data-testid="reconcile-bill-detail"]').trigger('click')
    await flushPromises()
    expect(fake.api.reconcileSettled).toHaveBeenCalledWith('acme', 'bills', 2)
    expect(fake.api.getBill).toHaveBeenCalledTimes(2)

    await trigger.trigger('click')
    await wrapper.get('[data-testid="void-bill-detail"]').trigger('click')
    expect(wrapper.get('[data-testid="bill-void-confirm"]').text()).toContain('BILL-000002')
    await wrapper.get('[data-testid="bill-void-yes"]').trigger('click')
    expect(fake.runBillAction).toHaveBeenCalledWith('acme', 2, 'void', undefined)
  })

  it('duplicates the open bill with its saved description from Actions', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/2')
    await wrapper.get('[data-testid="bill-detail-actions"] > button').trigger('click')
    await wrapper.get('[data-testid="duplicate-bill"]').trigger('click')
    expect(wrapper.get<HTMLInputElement>('[data-testid="bill-line-description"]').element.value).toBe('Supplies')
    expect(wrapper.get<HTMLInputElement>('[data-testid="bill-number"]').element.value).not.toBe('BILL-000002')
  })

  it('posts the viewed draft from Actions', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/2')
    await wrapper.get('[data-testid="bill-detail-actions"] > button').trigger('click')
    await wrapper.get('[data-testid="post-bill-detail"]').trigger('click')
    await flushPromises()
    expect(fake.runBillAction).toHaveBeenCalledWith('acme', 2, 'post', undefined)
  })

  it('links the exact amounts applied by each payment', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.getBill).mockResolvedValueOnce({
      ...POSTED, contact_id: 4, lines: [],
      applied_payments: [{ payment_id: 21, payment_no: 'PAY-21', payment_date: '2026-08-10', amount_cents: 12345 }],
    })
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/2')
    const row = wrapper.get('[data-testid="bill-payment-application-row"]')
    expect(row.get('a').attributes('href')).toBe('/acme/purchases/bill-payments/21')
    expect(row.findAll('td').map((cell) => cell.text())).toEqual(['PAY-21', '2026-08-10', '123.45'])
  })

  it('edits a draft bill through the Laravel edit path', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/purchases/bills/2')
    await wrapper.get('[data-testid="bill-detail-actions"] > button').trigger('click')
    await wrapper.get('[data-testid="edit-bill"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="bill-form"]').exists()).toBe(true)
    await wrapper.get('[data-testid="bill-number"]').setValue('BILL-000002')
    await wrapper.get('[data-testid="bill-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()
    expect(fake.api.updateBill).toHaveBeenCalledWith(
      'acme',
      2,
      expect.objectContaining({ bill_no: 'BILL-000002' }),
      undefined,
    )
  })

})
