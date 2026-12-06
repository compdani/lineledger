// @vitest-environment happy-dom
import { chooseCombo } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { BillPaymentResult, DocumentsApi } from '@/documents/api'
import BillPaymentsView from './BillPaymentsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function payment(overrides: Partial<BillPaymentResult> = {}): BillPaymentResult {
  return {
    id: 21,
    record_id: 'pay-21',
    contact_id: 4,
    contact_name: 'Paper Co',
    payment_type: 'vendor',
    payment_no: 'PAY-000021',
    payment_date: '2026-05-10',
    paid_from_account_id: 1,
    paid_from_account_name: '1000 — Chequing',
    reference: '',
    amount_cents: 10000,
    memo: '',
    status: 'posted',
    applications: [{ bill_id: 7, amount_cents: 10000 }],
    updated: '2026-05-10 00:00:00.000Z',
    ...overrides,
  }
}

function makeFake(initialPayments: BillPaymentResult[] = [payment()]) {
  let payments = initialPayments
  const listBillPayments = vi.fn(async () => ({ items: payments }))
  const getBillPayment = vi.fn(async (_slug: string, id: number) => payments.find((row) => row.id === id) ?? payment({ id }))
  const getBillPaymentOptions = vi.fn(async () => ({
    contacts: [{ id: 4, record_id: 'c4', display_name: 'Paper Co', account_no: 'A-1' }],
    accounts: [{ id: 1, code: '1000', name: 'Chequing', label: '1000 — Chequing' }],
    payment_methods: [{ id: 2, name: 'Cheque', is_cheque: true, is_active: true, updated: '' }],
    open_bills: [
      { bill_id: 7, contact_id: 4, vendor_name: 'Paper Co', bill_no: 'BILL-7', bill_date: '2026-05-01', due_date: '2026-05-20', balance_cents: 10000, currency_code: '' },
    ],
    credit_summary: { credit_cents: 3000, open_bills_cents: 10000, net_cents: 7000 },
    home_currency_code: 'USD',
    next_payment_no: 'PAY-000022',
  }))
  const createBillPayment = vi.fn(async (_slug: string, payload: { amount_cents: number; payment_no?: string }) => {
    const created = payment({ id: 22, payment_no: payload.payment_no ?? 'PAY-000022', status: 'posted' })
    payments = [...payments, created]
    return created
  })
  const createBillPaymentBatch = vi.fn(async () => ({ payments: [payment({ id: 23 })], count: 1 }))
  const api = {
    listBillPayments,
    getBillPayment,
    getBillPaymentOptions,
    createBillPayment,
    createBillPaymentBatch,
    runBillPaymentAction: vi.fn(async () => payment()),
    updateBillPayment: vi.fn(async () => payment()),
    createBill: vi.fn(),
    updateBill: vi.fn(),
    getBill: vi.fn(),
    listBills: vi.fn(),
    getBillOptions: vi.fn(),
  } as unknown as DocumentsApi
  return { api, listBillPayments, getBillPaymentOptions, createBillPayment, createBillPaymentBatch }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/purchases/bill-payments') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/purchases/bill-payments', name: 'purchases-bill-payments', component: BillPaymentsView },
      { path: '/:company/purchases/bill-payments/create', name: 'purchases-bill-payments-create', component: BillPaymentsView },
      { path: '/:company/purchases/bill-payments/batch', name: 'purchases-bill-payments-batch', component: BillPaymentsView },
      { path: '/:company/purchases/bill-payments/:id', name: 'purchases-bill-payments-show', component: BillPaymentsView },
      { path: '/:company/purchases/bill-payments/:id/edit', name: 'purchases-bill-payments-edit', component: BillPaymentsView },
      { path: '/:company/reports/contact-statement/:id', name: 'report-contact-statement', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(BillPaymentsView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('BillPaymentsView', () => {
  it('lists bills and reimbursements with their type, payee, account and amount', async () => {
    const fake = makeFake([payment(), payment({ id: 23, payment_type: 'employee_reimbursement' })])
    const { wrapper } = await mountView(fake)
    const table = wrapper.get('[data-testid="bill-payment-table"]').text()
    expect(table).toContain('PAY-000021')
    expect(table).toContain('Paper Co')
    expect(table).toContain('1000 — Chequing')
    expect(table).toContain('100.00')
    expect(wrapper.get('thead').text()).toContain('Type')
    expect(wrapper.findAll('tbody tr').map((row) => row.findAll('td')[3]?.text())).toEqual(['Bill', 'Reimbursement'])
  })

  it.each([true, false])('shows only stored applications for an $888.88 payment (applied=%s)', async (applied) => {
    const fake = makeFake([payment({
      amount_cents: 88888,
      applications: applied ? [{ bill_id: 7, bill_no: 'BILL-/2', amount_cents: 88888 }] : [],
    })])
    const { wrapper } = await mountView(fake, '/acme/purchases/bill-payments/21')
    expect(wrapper.get('[data-testid="bill-payment-detail"]').text()).toContain('888.88')
    const rows = wrapper.findAll('[data-testid="payment-application-row"]')
    expect(rows).toHaveLength(applied ? 1 : 0)
    if (applied) {
      expect(rows[0]!.get('a').attributes('href')).toBe('/acme/purchases/bills/7')
      expect(rows[0]!.findAll('td').map((cell) => cell.text())).toEqual(['BILL-/2', '888.88'])
    }
  })

  it('reopens a fully paid bill in the payment edit table with its saved amount', async () => {
    const fake = makeFake([payment({
      amount_cents: 88888,
      applications: [{ bill_id: 99, bill_no: 'BILL-/2', due_date: '2026-05-09', amount_cents: 88888 }],
    })])
    const { wrapper } = await mountView(fake, '/acme/purchases/bill-payments/21/edit')
    const field = wrapper.get<HTMLInputElement>('[data-testid="bill-payment-apply-99"]')
    expect(field.element.value).toBe('888.88')
    expect(field.element.closest('tr')?.textContent).toContain('BILL-/2')
    expect(field.element.closest('tr')?.textContent).toContain('888.88')
  })

  it('voids the viewed payment through the actions menu', async () => {
    const fake = makeFake([payment({ record_id: undefined })])
    const { wrapper, router } = await mountView(fake, '/acme/purchases/bill-payments/21')
    await wrapper.get('[data-testid="payment-actions-menu"] > button').trigger('click')
    await wrapper.get('[data-testid="void-bill-payment"]').trigger('click')
    expect(wrapper.find('[data-testid="confirm-payment-void"]').exists()).toBe(true)
    expect(fake.api.runBillPaymentAction).not.toHaveBeenCalled()
    await wrapper.get('dialog[aria-label="Void payment"]').trigger('cancel')
    expect(wrapper.find('[data-testid="confirm-payment-void"]').exists()).toBe(false)
    await wrapper.get('[data-testid="payment-actions-menu"] > button').trigger('click')
    await wrapper.get('[data-testid="void-bill-payment"]').trigger('click')
    await wrapper.get('[data-testid="confirm-payment-void"]').trigger('click')
    await flushPromises()
    expect(fake.api.runBillPaymentAction).toHaveBeenCalledWith('acme', 21, 'void', undefined)
    expect(router.currentRoute.value.name).toBe('purchases-bill-payments')
  })

  it('shows the vendor available-credit panel and the AP statement link', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/purchases/bill-payments/create')
    await chooseCombo(wrapper.get('[data-testid="bill-payment-contact"]'), '4')
    await flushPromises()
    expect(fake.getBillPaymentOptions).toHaveBeenCalled()
    const panel = wrapper.get('[data-testid="payment-credit-summary"]')
    expect(panel.text()).toContain('30.00 in available credit')
    expect(panel.text()).toContain('100.00')
    expect(panel.text()).toContain('70.00')
    expect(panel.get('a').text()).toBe('See AP Statement')
    expect(panel.get('a').attributes('href')).toContain('/reports/contact-statement/4')
  })

  it('records and posts one payment for the selected bills', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake, '/acme/purchases/bill-payments/create')
    await chooseCombo(wrapper.get('[data-testid="bill-payment-contact"]'), '4')
    await flushPromises()
    await wrapper.get('[data-testid="bill-payment-apply-7"]').setValue('100.00')
    await wrapper.get('[data-testid="bill-payment-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createBillPayment).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        contact_id: 4,
        paid_from_account_id: 1,
        amount_cents: 10000,
        post: true,
        applications: [{ bill_id: 7, amount_cents: 10000 }],
      }),
    )
    expect(router.currentRoute.value.name).toBe('purchases-bill-payments-show')
  })

  it('posts the vendor payment type when paying a vendor', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/purchases/bill-payments/create')
    await wrapper.get('[data-testid="bill-payment-role"]').setValue('vendor')
    await flushPromises()
    await chooseCombo(wrapper.get('[data-testid="bill-payment-contact"]'), '4')
    await flushPromises()
    await wrapper.get('[data-testid="bill-payment-apply-7"]').setValue('100.00')
    await wrapper.get('[data-testid="bill-payment-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createBillPayment).toHaveBeenCalledWith('acme', expect.objectContaining({ payment_type: 'vendor', contact_id: 4 }))
  })

  it('posts the reimbursement payment type when paying an employee', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/purchases/bill-payments/create')
    await wrapper.get('[data-testid="bill-payment-role"]').setValue('employee')
    await flushPromises()
    await chooseCombo(wrapper.get('[data-testid="bill-payment-contact"]'), '4')
    await flushPromises()
    await wrapper.get('[data-testid="bill-payment-apply-7"]').setValue('100.00')
    await wrapper.get('[data-testid="bill-payment-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createBillPayment).toHaveBeenCalledWith('acme', expect.objectContaining({
      payment_type: 'employee_reimbursement', contact_id: 4, post: true,
      applications: [{ bill_id: 7, amount_cents: 10000 }],
    }))
  })

  it('pays open bills across suppliers in one batch', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake, '/acme/purchases/bill-payments/batch')
    await wrapper.get('[data-testid="batch-apply-7"]').setValue('100.00')
    await wrapper.get('[data-testid="bill-payment-batch-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createBillPaymentBatch).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        paid_from_account_id: 1,
        rows: [{ bill_id: 7, amount_cents: 10000 }],
      }),
    )
    expect(router.currentRoute.value.name).toBe('purchases-bill-payments')
  })
})
