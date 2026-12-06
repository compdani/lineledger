// @vitest-environment happy-dom
import { comboValue, selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString } from '@/accounting/api'
import type { CustomerReceiptResult, DocumentsApi, InvoiceSummary, SalesDocumentOptions } from '@/documents/api'
import { en } from '@/i18n/en'
import ReceiptsView from './ReceiptsView.vue'

afterEach(() => { vi.clearAllMocks() })

function receipt(overrides: Partial<CustomerReceiptResult> = {}): CustomerReceiptResult {
  return {
    id: 12,
    record_id: 'rec-receipt-12',
    contact_id: 9,
    contact_name: 'Acme Customer',
    receipt_no: 'REC-000012',
    receipt_date: '2026-09-05',
    deposit_to_account_id: 1,
    payment_method_id: 2,
    payment_method: 'Visa',
    reference: 'CARD-1',
    amount_cents: 12000,
    refunded_cents: 0,
    unapplied_cents: 2000,
    memo: '',
    status: 'posted',
    applications: [{ invoice_id: 2, invoice_no: 'INV-000002', amount_cents: 10000 }],
    updated: '2026-09-05 00:00:00.000Z',
    ...overrides,
  }
}

function openInvoice(id: number, no: string, cents: number): InvoiceSummary {
  return {
    id, record_id: `rec-inv-${id}`, contact_id: 9, contact_name: 'Acme Customer', invoice_no: no,
    invoice_date: '2026-09-01', due_date: '2026-09-30', status: 'posted', subtotal_cents: cents,
    tax_cents: 0, total_cents: cents, amount_paid_cents: 0, memo: '', updated: '',
  }
}

function options(): SalesDocumentOptions {
  return {
    today: todayDateString(), next_receipt_number: 'REC-000020', company_currency_code: 'USD',
    customers: [{ id: 9, display_name: 'Acme Customer', active: true, preferred_payment_method_id: 2 }],
    accounts: [{ id: 1, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank', active: true }],
    items: [], tax_codes: [], terms: [], sales_reps: [],
    payment_methods: [{ id: 2, name: 'Visa' }],
    deposit_accounts: [
      { id: 1, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank', active: true },
      { id: 3, code: '1200', name: 'Undeposited Funds', type: 'asset', subtype: 'undeposited_funds', active: true },
    ],
    classes: [], locations: [], funds: [],
  }
}

function makeFake() {
  const listCustomerReceipts = vi.fn(async () => ({ items: [receipt()] }))
  const getCustomerReceipt = vi.fn(async () => receipt())
  const listInvoices = vi.fn(async (_slug: string, filters: { status?: string } = {}) => ({
    items: filters.status === 'partial'
      ? [openInvoice(3, 'INV-000003', 5000)]
      : [openInvoice(2, 'INV-000002', 10000), openInvoice(3, 'INV-000003', 5000)],
  }))
  const createCustomerReceipt = vi.fn(async () => receipt({ status: 'draft' }))
  const updateCustomerReceipt = vi.fn(async () => receipt())
  const runCustomerReceiptAction = vi.fn(async () => receipt())
  const refundCustomerReceipt = vi.fn(async () => ({ kind: 'card', receipt: receipt({ id: 30, amount_cents: -2000 }) }))
  const getSalesDocumentOptions = vi.fn(async () => options())
  const api = {
    listCustomerReceipts, getCustomerReceipt, listInvoices, createCustomerReceipt,
    updateCustomerReceipt, runCustomerReceiptAction, refundCustomerReceipt, getSalesDocumentOptions,
  } as unknown as DocumentsApi
  return { api, listCustomerReceipts, getCustomerReceipt, listInvoices, createCustomerReceipt, updateCustomerReceipt, runCustomerReceiptAction, refundCustomerReceipt }
}

function locks(acquired = true) {
  return {
    acquire: vi.fn(async () => acquired
      ? { acquired: true, enabled: true, token: 'lease', version: '1', noun: 'receipt' }
      : { acquired: false, enabled: true, noun: 'receipt', message: 'This receipt is being edited by someone else.' }),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '1' })),
    release: vi.fn(async () => undefined),
  }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/receipts', lockApi?: unknown) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/receipts', name: 'receipts', component: ReceiptsView },
      { path: '/:company/receipts/create', name: 'receipts-create', component: ReceiptsView },
      { path: '/:company/receipts/:id', name: 'receipts-show', component: ReceiptsView },
      { path: '/:company/receipts/:id/edit', name: 'receipts-edit', component: ReceiptsView },
      { path: '/:company/sales/invoices/:id', name: 'sales-invoices-show', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(ReceiptsView, {
    props: { api: fake.api, ...(lockApi ? { locks: lockApi as never } : {}) },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('ReceiptsView', () => {
  it('quick-picks a recent invoice and fills only that invoice application', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/receipts/create')
    const picker = wrapper.get('[data-testid="receipt-recent-invoices"]')
    const choices = picker.findAll('option').slice(1)
    expect(choices).toHaveLength(2)
    await picker.setValue(choices[1]!.element.value)
    const applied = wrapper.findAll<HTMLInputElement>('[data-testid="apply-input"]')
    const selected = applied.find((input) => input.element.value !== '0.00')
    expect(selected).toBeDefined()
    expect(applied.filter((input) => input.element.value !== '0.00')).toHaveLength(1)
    expect(selected!.element.closest('tr')?.textContent).toContain(choices[1]!.text().split(' — ')[0])
    expect((wrapper.get('[data-testid="receipt-amount"]').element as HTMLInputElement).value).toBe(selected!.element.value)
  })

  it('lists receipts with amounts, method and status', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    expect(fake.listCustomerReceipts).toHaveBeenCalledWith('acme', {
      q: undefined,
      page: 1,
      per_page: 25,
    })
    expect(wrapper.text()).toContain('REC-000012')
    expect(wrapper.text()).toContain('120.00')
    expect(wrapper.text()).toContain('Visa')
  })

  it('applies one payment across two invoices and posts it', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/receipts/create')
    await selectCombo(wrapper.get('[data-testid="receipt-contact"]'), '9')
    await flushPromises()
    expect(wrapper.text()).toContain('INV-000002')
    expect(wrapper.text()).toContain('INV-000003')
    await wrapper.get('[data-testid="receipt-amount"]').setValue('60.00')
    expect((wrapper.get('[data-testid="receipt-method"]').element as HTMLSelectElement).value).toBe('2')
    expect(comboValue(wrapper.get('[data-testid="receipt-account"]'))).toBe('3')
    const inputs = wrapper.findAll('[data-testid="apply-input"]')
    await inputs[0].setValue('30.00')
    await inputs[1].setValue('30.00')
    await flushPromises()
    await wrapper.get('[data-testid="save-receipt"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.createCustomerReceipt).toHaveBeenCalledWith('acme', expect.objectContaining({
      contact_id: 9,
      amount_cents: 6000,
      payment_method_id: 2,
      applications: [
        { invoice_id: 2, amount_cents: 3000 },
        { invoice_id: 3, amount_cents: 3000 },
      ],
    }))
    expect(fake.runCustomerReceiptAction).toHaveBeenCalledWith('acme', 12, 'post', undefined)
  })

  it('shows applied invoices and unapplied credit on the receipt', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/receipts/12')
    expect(wrapper.text()).toContain('INV-000002')
    expect(wrapper.text()).toContain('Unapplied credit')
    expect(wrapper.text()).toContain('20.00')
  })

  it('refunds the unapplied credit by card with the receipt lease', async () => {
    const fake = makeFake()
    const lease = locks(true)
    const { wrapper } = await mountView(fake, '/acme/receipts/12', lease)
    await wrapper.get('[data-testid="refund-receipt"]').trigger('click')
    await flushPromises()
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.find('[data-testid="refund-form"]').exists()).toBe(false)
    await wrapper.get('[data-testid="refund-receipt"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="refund-form"]').trigger('submit')
    await flushPromises()

    expect(lease.acquire).toHaveBeenCalledWith('acme', 'customer_receipts', 'rec-receipt-12', false)
    expect(fake.refundCustomerReceipt).toHaveBeenCalledWith('acme', 12, expect.objectContaining({
      method: 'card', amount_cents: 2000,
    }), { token: 'lease', version: '1' })
  })

  it('updates and reposts a posted receipt with the lease', async () => {
    const fake = makeFake()
    const lease = locks(true)
    const { wrapper } = await mountView(fake, '/acme/receipts/12/edit', lease)
    await wrapper.get('[data-testid="save-receipt"]').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(fake.updateCustomerReceipt).toHaveBeenCalledWith('acme', 12, expect.any(Object), { token: 'lease', version: '1' })
    expect(fake.runCustomerReceiptAction).toHaveBeenCalledWith('acme', 12, 'post', { token: 'lease', version: '1' })
  })

  it('blocks the edit form when someone else holds the lease', async () => {
    const fake = makeFake()
    const lease = locks(false)
    const { wrapper } = await mountView(fake, '/acme/receipts/12/edit', lease)
    expect(wrapper.text()).toContain('being edited')
  })
})
