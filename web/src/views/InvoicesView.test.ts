// @vitest-environment happy-dom
import { comboRoot, comboValue, selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString } from '@/accounting/api'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import type { InvoiceSettingsApi } from '@/companies/invoiceSettings'
import type { DocumentsApi, InvoiceResult, InvoiceSummary, SalesDocumentOptions } from '@/documents/api'
import { DocumentsApiError } from '@/documents/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import InvoicesView from './InvoicesView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

function invoice(overrides: Partial<InvoiceSummary> = {}): InvoiceSummary {
  return {
    id: 1,
    record_id: 'rec-1',
    contact_id: 9,
    contact_name: 'Acme Customer',
    invoice_no: 'INV-000001',
    invoice_date: '2026-02-01',
    due_date: '2026-02-28',
    status: 'draft',
    subtotal_cents: 100000,
    tax_cents: 13000,
    total_cents: 113000,
    amount_paid_cents: 0,
    memo: '',
    updated: '2026-02-01 00:00:00.000Z',
    ...overrides,
  }
}

const DRAFT = invoice()
const POSTED = invoice({ contact_email: 'buyer@client.test', id: 2, record_id: 'rec-2', invoice_no: 'INV-000002', status: 'posted' })
const VOIDED = invoice({ id: 3, record_id: 'rec-3', invoice_no: 'INV-000003', status: 'voided' })

function options(): SalesDocumentOptions {
  return {
    today: todayDateString(),
    next_invoice_number: 'INV-000010',
    email_default_message: 'Please find your invoice attached.',
    company_currency_code: 'USD',
    customers: [{ id: 9, display_name: 'Acme Customer', active: true, default_terms_id: 5 }],
    accounts: [{ id: 3, code: '4000', name: 'Revenue', type: 'income', subtype: 'income', active: true }],
    items: [],
    tax_codes: [],
    terms: [{ id: 5, name: 'Net 30', days: 30 }],
    sales_reps: [{ id: 7, name: 'Sam Rep' }],
    payment_methods: [{ id: 2, name: 'Visa' }],
    deposit_accounts: [{ id: 1, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank', active: true }],
    classes: [{ id: 11, name: 'Consulting' }],
    locations: [{ id: 12, name: 'Downtown' }],
    funds: [{ id: 13, name: 'General' }],
  }
}

const DETAIL: InvoiceResult = {
  ...invoice({ id: 2, record_id: 'rec-2', invoice_no: 'INV-000002', status: 'paid', amount_paid_cents: 113000 }),
  contact_id: 9,
  contact_email: 'buyer@client.test',
  sales_rep_id: 7,
  sales_rep_name: 'Sam Rep',
  terms_id: 5,
  terms_name: 'Net 30',
  journal_entry_id: 77,
  lines: [{ id: 1, account_id: 3, description: 'Work', quantity: '1', unit_price_cents: 100000, line_subtotal_cents: 100000, line_tax_cents: 13000, line_total_cents: 113000, line_order: 0 }],
  payments: [{ application_id: 41, receipt_id: 12, receipt_no: 'REC-000012', receipt_date: '2026-02-05', payment_method: 'Visa', reference: 'CARD-1', amount_cents: 113000 }],
  overpayments: [{ receipt_id: 13, receipt_no: 'REC-000013', receipt_date: '2026-02-06', payment_method: 'Visa', payment_method_id: 2, deposit_to_account_id: 1, reference: '', amount_cents: 25000, applied_cents: 0, refunded_cents: 0, remaining_cents: 25000 }],
}

function makeFake(list: InvoiceSummary[] = [DRAFT, POSTED, VOIDED]) {
  const listInvoices = vi.fn(async () => ({ items: list }))
  const getInvoice = vi.fn(async () => DETAIL)
  const createInvoice = vi.fn(async (_slug: string, payload: { invoice_no?: string }) => ({
    ...invoice({ id: 99, invoice_no: payload.invoice_no ?? 'INV-000099' }), contact_id: 9, lines: [],
  }))
  const updateInvoice = vi.fn(async () => ({ ...DETAIL, status: 'posted' }))
  const runInvoiceAction = vi.fn(async (_slug: string, id: number, action: string) => ({
    ...invoice({ id, status: action === 'post' ? 'posted' : 'voided' }), contact_id: 9, lines: [],
  }))
  const refundInvoice = vi.fn(async () => ({
    kind: 'card',
    receipt: { id: 20, contact_id: 9, receipt_no: 'REC-000020', receipt_date: '2026-02-07', deposit_to_account_id: 1, reference: '', amount_cents: -25000, memo: '', status: 'posted', applications: [], updated: '' },
  }))
  const getSalesDocumentOptions = vi.fn(async () => options())
  const api = {
    listInvoices, getInvoice, createInvoice, updateInvoice, runInvoiceAction, refundInvoice,
    getSalesDocumentOptions,
  } as unknown as DocumentsApi
  return { api, listInvoices, getInvoice, createInvoice, updateInvoice, runInvoiceAction, refundInvoice, getSalesDocumentOptions }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/sales/invoices', locks?: EditLocksApi, settings?: InvoiceSettingsApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/sales/invoices', name: 'sales-invoices', component: InvoicesView },
      { path: '/:company/sales/invoices/create', name: 'sales-invoices-create', component: InvoicesView },
      { path: '/:company/sales/invoices/:id', name: 'sales-invoices-show', component: InvoicesView },
      { path: '/:company/sales/invoices/:id/edit', name: 'sales-invoices-edit', component: InvoicesView },
      { path: '/:company/receipts/create', name: 'receipts-create', component: { template: '<div />' } },
      { path: '/:company/receipts/:id', name: 'receipts-show', component: { template: '<div />' } },
      { path: '/:company/sales/credit-memos/create', name: 'credit-memos-create', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InvoicesView, {
    props: { api: fake.api, locks, settings: settings ?? { forDocuments: vi.fn().mockResolvedValue({}), get: vi.fn(), update: vi.fn() } },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

function fakeLocks(acquired: boolean) {
  return {
    acquire: vi.fn(async () => acquired
      ? { acquired: true, enabled: true, token: 'lease', version: '1', noun: 'invoice' }
      : { acquired: false, enabled: true, noun: 'invoice', message: 'This invoice is being edited by someone else.' }),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '1' })),
    release: vi.fn(async () => undefined),
  }
}

describe('InvoicesView', () => {
  it('persists a column choice under the company lease and updates the matching row field', async () => {
    rememberMe({
      id: 'staff', name: 'Tester', email: 'staff@example.test', locale: 'en', audience: 'staff',
      companies: [{ id: 'company-id', slug: 'acme', name: 'Acme', role: 'admin', sections: ['customers', 'settings'] }],
    })
    const settings: InvoiceSettingsApi = {
      forDocuments: vi.fn().mockResolvedValue({ show_item_column: true, show_account_column: true }),
      get: vi.fn(),
      update: vi.fn().mockResolvedValueOnce({ show_item_column: false, show_account_column: true })
        .mockResolvedValueOnce({ show_item_column: true, show_account_column: true }),
    }
    const locks = fakeLocks(true) as unknown as EditLocksApi
    const { wrapper } = await mountView(makeFake(), '/acme/sales/invoices/create', locks, settings)
    const menu = wrapper.get('[data-testid="invoice-field-visibility"]')
    const trigger = menu.get('button')
    const table = wrapper.get('table[aria-label="Line items"]')
    expect(table.get('th[data-col="item"]').text()).toBe('Item')
    await trigger.trigger('click')
    expect(menu.text()).toContain('Header fields')
    expect(menu.text()).toContain('Line columns')
    const item = menu.get('[data-testid="invoice-field-show_item_column"]')
    await item.setValue(false)
    await flushPromises()
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'companies', 'company-id', false)
    expect(settings.update).toHaveBeenLastCalledWith('acme', { show_item_column: false }, { token: 'lease', version: '1' })
    expect(table.find('th[data-col="item"]').exists()).toBe(false)
    expect(table.find('[data-testid="invoice-line-item"]').exists()).toBe(false)
    expect(table.find('[data-testid="invoice-line-account"]').exists()).toBe(true)
    await item.setValue(true)
    await flushPromises()
    expect(settings.update).toHaveBeenLastCalledWith('acme', { show_item_column: true }, { token: 'lease', version: '1' })
    expect(table.find('[data-testid="invoice-line-item"]').exists()).toBe(true)
    await item.trigger('keydown', { key: 'Escape' })
    expect(trigger.attributes('aria-expanded')).toBe('false')
    wrapper.unmount()
  })

  it('lists invoices with statuses, exact totals, paid, and balance due', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.listInvoices).toHaveBeenCalledWith('acme', {
      q: undefined,
      status: undefined,
      page: 1,
      per_page: 25,
    })
    const table = wrapper.get('[data-testid="invoice-table"]').text()
    expect(table).toContain('INV-000001')
    expect(table).toContain('1,130.00')
    expect(wrapper.get('[data-testid="invoice-status-1"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="invoice-status-2"]').text()).toBe('Posted')
    expect(wrapper.get('[data-testid="invoice-status-3"]').text()).toBe('Void')
    const firstMenu = wrapper.get('[data-testid="invoice-row-1"] [data-testid="invoice-row-actions"]')
    await firstMenu.trigger('click')
    expect(wrapper.find('[data-testid="post-invoice-1"]').exists()).toBe(true)
    await firstMenu.trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[data-testid="post-invoice-1"]').exists()).toBe(false)
    await wrapper.get('[data-testid="invoice-row-2"] [data-testid="invoice-row-actions"]').trigger('click')
    expect(wrapper.find('[data-testid="receive-invoice-2"]').exists()).toBe(true)
  })

  it('posts a draft invoice from the list with the edit lease', async () => {
    const fake = makeFake()
    const locks = fakeLocks(true)
    const { wrapper } = await mountView(fake, '/acme/sales/invoices', locks as unknown as EditLocksApi)

    await wrapper.get('[data-testid="invoice-row-1"] [data-testid="invoice-row-actions"]').trigger('click')
    await wrapper.get('[data-testid="post-invoice-1"]').trigger('click')
    await flushPromises()

    expect(locks.acquire).toHaveBeenCalledWith('acme', 'invoices', 'rec-1', false)
    expect(fake.runInvoiceAction).toHaveBeenCalledWith('acme', 1, 'post', { token: 'lease', version: '1' })
    expect(wrapper.text()).toContain('posted')
  })

  it('does not post while someone else holds the invoice lease', async () => {
    const fake = makeFake()
    const locks = fakeLocks(false)
    const { wrapper } = await mountView(fake, '/acme/sales/invoices', locks as unknown as EditLocksApi)

    await wrapper.get('[data-testid="invoice-row-1"] [data-testid="invoice-row-actions"]').trigger('click')
    await wrapper.get('[data-testid="post-invoice-1"]').trigger('click')
    await flushPromises()

    expect(fake.runInvoiceAction).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('being edited')
  })

  it('creates a customer typed in the new-customer field in the same save', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/create')

    await wrapper.get('[data-testid="invoice-customer"]').setValue('Fresh')
    await wrapper.get('[data-testid="invoice-new-customer-start"]').trigger('click')
    await wrapper.get('[data-testid="invoice-new-customer"]').setValue('Fresh Customer')
    await selectCombo(wrapper.get('[data-testid="invoice-line-account"]'), '3')
    await wrapper.get('[data-testid="invoice-line-quantity"]').setValue('1')
    await wrapper.get('[data-testid="invoice-line-unit-price"]').setValue('10.00')
    await flushPromises()

    await wrapper.get('[data-testid="invoice-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    const payload = fake.createInvoice.mock.calls[0][1] as Record<string, unknown>
    expect(payload.contact_id).toBe(0)
    expect(payload.new_contact_name).toBe('Fresh Customer')
  })

  it('clears a typed customer when the user chooses an existing customer', async () => {
    const { wrapper } = await mountView(makeFake(), '/acme/sales/invoices/create')
    expect(wrapper.find('[data-testid="invoice-new-customer"]').exists()).toBe(false)
    const customer = () => wrapper.get('[data-testid="invoice-customer"]')
    await customer().setValue('Discarded name')
    await wrapper.get('[data-testid="invoice-new-customer-start"]').trigger('click')
    await comboRoot(wrapper.get('[data-testid="invoice-new-customer"]')).get('[aria-label="Cancel new name"]').trigger('click')
    await selectCombo(customer(), '9')
    expect(wrapper.find('[data-testid="invoice-new-customer"]').exists()).toBe(false)
    expect(comboValue(customer())).toBe('9')
    await selectCombo(customer(), '')
    expect((customer().element as HTMLInputElement).value).toBe('')
  })

  it('creates an invoice with terms, sales rep, dimensions and per-line discounts', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/create')

    await selectCombo(wrapper.get('[data-testid="invoice-customer"]'), '9')
    await selectCombo(wrapper.get('[data-testid="invoice-line-account"]'), '3')
    await wrapper.get('[data-testid="invoice-line-description"]').setValue('Adjusted')
    await wrapper.get('[data-testid="invoice-line-quantity"]').setValue('1')
    await wrapper.get('[data-testid="invoice-line-unit-price"]').setValue('100.00')
    await wrapper.get('[data-testid="invoice-line-service-date"]').setValue('2026-01-15')
    await wrapper.get('[data-testid="invoice-line-markup-pct"]').setValue('5')
    await wrapper.get('[data-testid="invoice-line-discount-pct"]').setValue('10')
    await wrapper.get('[data-testid="invoice-line-class"]').setValue('11')
    await wrapper.get('[data-testid="invoice-line-location"]').setValue('12')
    await wrapper.get('[data-testid="invoice-line-fund"]').setValue('13')
    await flushPromises()

    expect(wrapper.get('[data-testid="invoice-subtotal"]').text()).toBe('94.50')

    await wrapper.get('[data-testid="invoice-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    const payload = fake.createInvoice.mock.calls[0][1] as Record<string, unknown>
    expect(payload.contact_id).toBe(9)
    expect(payload.terms_id).toBe(5)
    expect(payload.lines).toEqual([expect.objectContaining({
      account_id: 3,
      description: 'Adjusted',
      service_date: '2026-01-15',
      quantity: '1',
      unit_price_cents: 10000,
      line_discount_pct: '10',
      line_markup_pct: '5',
      class_id: 11,
      location_id: 12,
      fund_id: 13,
    })])
  })

  it('shows applied payments and overpayments and refunds the overpayment', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/2')

    expect(wrapper.text()).toContain('REC-000012')
    expect(wrapper.text()).toContain('Overpayment')
    expect(wrapper.text()).toContain('250.00')

    await wrapper.get('[data-testid="refund-invoice"]').trigger('click')
    await flushPromises()
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.find('[data-testid="refund-form"]').exists()).toBe(false)
    await wrapper.get('[data-testid="refund-invoice"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="refund-form"]').trigger('submit')
    await flushPromises()

    expect(fake.refundInvoice).toHaveBeenCalledWith('acme', 2, expect.objectContaining({
      method: 'card', amount_cents: 25000, refunded_receipt_id: 13,
    }))
    expect(wrapper.text()).toContain('Card refund recorded.')
  })

  it('reposts a posted invoice through updateInvoice with the lease', async () => {
    const fake = makeFake()
    const locks = fakeLocks(true)
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/2/edit', locks as unknown as EditLocksApi)

    await wrapper.get('[data-testid="invoice-line-unit-price"]').setValue('1200.00')
    await flushPromises()
    await wrapper.get('[data-testid="invoice-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.updateInvoice).toHaveBeenCalledWith('acme', 2, expect.any(Object), { token: 'lease', version: '1' })
  })

  it('defaults to the company form style, applies a template and sends invoice fields', async () => {
    const fake = makeFake()
    fake.getSalesDocumentOptions.mockResolvedValueOnce({
      ...options(),
      show_template: true,
      default_form_style_id: 21,
      form_styles: [
        { id: 21, name: 'House Style', layout: 'classic', show_logo: true, is_default: true },
        { id: 22, name: 'Airy', layout: 'airy', show_logo: false, accent_color: '#aa12bc', is_default: false },
      ],
      invoice_templates: [{
        id: 31, record_id: 'tpl-31', name: 'Retainer', is_active: true,
        lines: [
          { id: 311, account_id: 3, description: 'Consulting', quantity: '10.0000', unit_price_cents: 10000, tax_code_id: 0, line_order: 0 },
          { id: 312, account_id: 3, description: 'Setup', quantity: '1.0000', unit_price_cents: 2500, line_order: 1 },
        ],
      }],
    })
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/create')

    expect(wrapper.find('[data-testid="invoice-form-style"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="invoice-form-style"]').element as HTMLSelectElement).value).toBe('21')
    await wrapper.get('[data-testid="invoice-template-picker"]').setValue('31')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="invoice-line"]')).toHaveLength(2)
    expect((wrapper.get('[data-testid="invoice-line-quantity"]').element as HTMLInputElement).value).toBe('10')

    await selectCombo(wrapper.get('[data-testid="invoice-customer"]'), '9')
    await wrapper.get('[data-testid="invoice-form-style"]').setValue('22')
    await wrapper.get('[data-testid="invoice-ship-date"]').setValue('2026-02-03')
    await wrapper.get('[data-testid="invoice-ship-via"]').setValue('Purolator')
    await wrapper.get('[data-testid="invoice-fob"]').setValue('Origin')
    await wrapper.get('[data-testid="invoice-tracking-no"]').setValue('TRK-1')
    await wrapper.get('[data-testid="invoice-customer-message"]').setValue('Thanks!')
    await wrapper.get('[data-testid="invoice-form"]').trigger('submit')
    await flushPromises()

    const payload = fake.createInvoice.mock.calls[0][1] as Record<string, unknown>
    expect(payload.form_style_id).toBe(22)
    expect(payload.ship_date).toBe('2026-02-03')
    expect(payload.ship_via).toBe('Purolator')
    expect(payload.fob).toBe('Origin')
    expect(payload.tracking_no).toBe('TRK-1')
    expect(payload.customer_message).toBe('Thanks!')
  })

  it('shows whole percentages unchanged and saves the payment schedule under the lease', async () => {
    const fake = makeFake()
    const saveInvoicePaymentSchedule = vi.fn(async () => ({ requests: [] }))
    Object.assign(fake.api, { saveInvoicePaymentSchedule })
    fake.getInvoice.mockResolvedValue({
      ...DETAIL,
      payment_schedule: { requests: [
        { id: 1, label: 'Deposit', request_type: 'percent', percent: '50', amount_cents: 56500, status: 'paid', sort_order: 0 },
        { id: 2, label: 'Rest', request_type: 'fixed', amount_cents: 56500, status: 'requested', sort_order: 1 },
      ] },
    })
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/2', fakeLocks(true) as unknown as EditLocksApi)
    await wrapper.get('[data-testid="edit-schedule"]').trigger('click')
    const rows = wrapper.findAll('[data-testid="milestone-edit-row"]')
    expect((rows[0]!.findAll('input')[1]!.element as HTMLInputElement).value).toBe('50')

    await rows[1]!.findAll('input')[1]!.setValue('abc')
    await wrapper.get('[data-testid="save-schedule"]').trigger('click')
    await flushPromises()
    expect(saveInvoicePaymentSchedule).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="schedule-error"]').text()).toContain('dollars and cents')

    await rows[1]!.findAll('input')[1]!.setValue('565.00')
    await wrapper.get('[data-testid="save-schedule"]').trigger('click')
    await flushPromises()
    expect(saveInvoicePaymentSchedule).toHaveBeenCalledWith('acme', 2, [
      { label: 'Deposit', type: 'percent', percent: '50' },
      { label: 'Rest', type: 'fixed', amount_cents: 56500 },
    ], { token: 'lease', version: '1' })
  })

  it('hides inactive templates and the style picker when the company has none', async () => {
    const fake = makeFake()
    fake.getSalesDocumentOptions.mockResolvedValueOnce({
      ...options(),
      invoice_templates: [{ id: 80, record_id: 'template-disabled', name: 'Inactive', is_active: false, lines: [] }],
    })
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/create')
    expect(wrapper.find('[data-testid="invoice-form-style"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="invoice-template-picker"]').exists()).toBe(false)
  })

  it('dismisses the receive payment dialog', async () => {
    const fake = makeFake()
    fake.getInvoice.mockResolvedValueOnce({ ...DETAIL, status: 'posted', amount_paid_cents: 0 })
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/2')
    const receive = wrapper.findAll('button').find((button) => button.text() === 'Receive payment')
    expect(receive).toBeDefined()
    await receive!.trigger('click')
    await flushPromises()
    await wrapper.get('dialog[aria-label="Receive payment"]').trigger('cancel')
    expect(wrapper.find('dialog[aria-label="Receive payment"]').exists()).toBe(false)
  })

  it('sends the invoice from the show page with recipients and message', async () => {
    const fake = makeFake()
    fake.getSalesDocumentOptions.mockResolvedValueOnce({ ...options(), email_cc_self: true })
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ sent: true }), {
      status: 200, headers: { 'Content-Type': 'application/json' },
    }))
    const originalFetch = globalThis.fetch
    globalThis.fetch = fetchMock as unknown as typeof fetch
    try {
      const { wrapper } = await mountView(fake, '/acme/sales/invoices/2')
      await wrapper.get('[data-testid="invoice-actions-menu"]').trigger('click')
      await wrapper.get('[data-testid="send-invoice-email"]').trigger('click')
      await wrapper.get('dialog').trigger('cancel')
      expect(wrapper.find('[data-testid="send-invoice-form"]').exists()).toBe(false)
      expect(fetchMock.mock.calls.some((args: unknown[]) => String(args[0]).includes('/actions/send-portal'))).toBe(false)
      await wrapper.get('[data-testid="invoice-actions-menu"]').trigger('click')
      await wrapper.get('[data-testid="send-invoice-email"]').trigger('click')
      expect((wrapper.get('[data-testid="send-invoice-message"]').element as HTMLTextAreaElement).value).toBe(
        'Please find your invoice attached.',
      )
      expect((wrapper.get('[data-testid="send-invoice-cc-self"]').element as HTMLInputElement).checked).toBe(true)
      expect((wrapper.get('[data-testid="send-invoice-to"]').element as HTMLInputElement).value).toBe('buyer@client.test')
      await wrapper.get('[data-testid="send-invoice-cc"]').setValue('cc@client.test')
      await wrapper.get('[data-testid="send-invoice-bcc"]').setValue('bcc@client.test')
      await wrapper.get('[data-testid="send-invoice-message"]').setValue('Here you go.')
      await wrapper.get('[data-testid="send-invoice-form"]').trigger('submit')
      await flushPromises()

      expect(fetchMock).toHaveBeenCalled()
      const call = (fetchMock.mock.calls as unknown[][]).find((args) => String(args[0] ?? '').includes('/actions/send-portal'))
      expect(call).toBeDefined()
      const [url, init] = call as unknown as [string, RequestInit]
      expect(String(url)).toBe('/api/lineledger/companies/acme/invoices/2/actions/send-portal')
      expect(JSON.parse(String(init.body))).toEqual({
        to: 'buyer@client.test', cc: 'cc@client.test', bcc: 'bcc@client.test', message: 'Here you go.',
      })
      expect(wrapper.text()).toContain('Invoice sent to buyer@client.test.')
    } finally {
      globalThis.fetch = originalFetch
    }
  })

  it('surfaces a 409 conflict message', async () => {
    const fake = makeFake()
    fake.updateInvoice.mockRejectedValueOnce(new DocumentsApiError(409, 'Someone else changed this invoice.'))
    const locks = fakeLocks(true)
    const { wrapper } = await mountView(fake, '/acme/sales/invoices/2/edit', locks as unknown as EditLocksApi)

    await wrapper.get('[data-testid="invoice-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('Someone else changed this invoice.')
  })
  it('hides class, location and sales-rep fields when the module switches are off', async () => {
    const fake = makeFake()
    vi.stubGlobal('fetch', vi.fn(async () =>
      new Response(JSON.stringify({
        features: { features_classes: false, features_locations: false, features_employees: false },
      }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
    ))
    const { wrapper } = await mountView(fake, '/modules-off/sales/invoices/create')
    await flushPromises()
    await flushPromises()

    expect(wrapper.find('[data-testid="invoice-line-class"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="invoice-line-location"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Sales rep')
  })

})
