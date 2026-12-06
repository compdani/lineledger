// @vitest-environment happy-dom
import { selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString } from '@/accounting/api'
import { CREDIT_MEMO_TOTAL_ERROR } from '@/documents/creditMemoLines'
import type { CreditMemoResult, CreditMemoSummary, DocumentsApi, SalesDocumentOptions } from '@/documents/api'
import { en } from '@/i18n/en'
import CreditMemosView from './CreditMemosView.vue'

afterEach(() => { vi.clearAllMocks() })

function memo(overrides: Partial<CreditMemoSummary> = {}): CreditMemoSummary {
  return {
    id: 1,
    record_id: 'rec-cm-1',
    contact_id: 9,
    contact_name: 'Acme',
    credit_memo_no: 'CM-000001',
    credit_memo_date: '2026-05-20',
    status: 'draft',
    subtotal_cents: 86016,
    tax_cents: 0,
    total_cents: 86016,
    memo: '',
    updated: '2026-05-20 00:00:00.000Z',
    ...overrides,
  }
}

function options(): SalesDocumentOptions {
  return {
    today: todayDateString(),
    next_credit_memo_number: 'CM-000010',
    company_currency_code: 'USD',
    customers: [{ id: 9, display_name: 'Acme', active: true }],
    accounts: [
      { id: 4000, code: '4000', name: 'Premium', type: 'income', subtype: 'income', active: true },
      { id: 4100, code: '4100', name: 'Standard', type: 'income', subtype: 'income', active: true },
      { id: 2200, code: '2200', name: 'GST', type: 'income', subtype: 'income', active: true },
      { id: 4900, code: '4900', name: 'Card fees', type: 'income', subtype: 'income', active: true },
    ],
    items: [],
    tax_codes: [],
    terms: [],
    sales_reps: [{ id: 7, name: 'Sam Rep' }],
    payment_methods: [{ id: 2, name: 'Visa' }],
    deposit_accounts: [{ id: 1, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank', active: true }],
    classes: [],
    locations: [],
    funds: [],
  }
}

const DETAIL: CreditMemoResult = {
  ...memo({ id: 8, record_id: 'rec-cm-8', credit_memo_no: 'CM-000008', status: 'posted', total_cents: 86016 }),
  contact_id: 9,
  sales_rep_id: 7,
  sales_rep_name: 'Sam Rep',
  refunded_cents: 0,
  refunds: [],
  journal_entry_id: 12,
  lines: [{ id: 1, account_id: 4000, description: 'Premium', quantity: '1', unit_price_cents: 86016, line_subtotal_cents: 86016, line_tax_cents: 0, line_total_cents: 86016, line_order: 0 }],
}

function makeFake() {
  const listCreditMemos = vi.fn(async () => ({ items: [memo()] }))
  const getCreditMemo = vi.fn(async () => DETAIL)
  const createCreditMemo = vi.fn(async () => memo({ id: 8, credit_memo_no: 'CM-000008', status: 'draft' }))
  const updateCreditMemo = vi.fn(async () => ({ ...DETAIL, status: 'posted' }))
  const runCreditMemoAction = vi.fn(async () => DETAIL)
  const refundCreditMemo = vi.fn(async () => ({ kind: 'card', receipt: DETAIL }))
  const getSalesDocumentOptions = vi.fn(async () => options())
  const api = {
    listCreditMemos, getCreditMemo, createCreditMemo, updateCreditMemo, runCreditMemoAction,
    refundCreditMemo, getSalesDocumentOptions,
  } as unknown as DocumentsApi
  return { api, listCreditMemos, getCreditMemo, createCreditMemo, updateCreditMemo, runCreditMemoAction, refundCreditMemo }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/sales/credit-memos/create', locks?: unknown) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/sales/credit-memos', name: 'credit-memos', component: CreditMemosView },
      { path: '/:company/sales/credit-memos/create', name: 'credit-memos-create', component: CreditMemosView },
      { path: '/:company/sales/credit-memos/:id', name: 'credit-memos-show', component: CreditMemosView },
      { path: '/:company/sales/credit-memos/:id/edit', name: 'credit-memos-edit', component: CreditMemosView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(CreditMemosView, { props: { api: fake.api, ...(locks ? { locks: locks as never } : {}) }, global: { plugins: [router, i18n] } })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

async function fillLine(
  wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'],
  index: number,
  values: { account: string; description: string; quantity: string; price: string; tax?: string },
) {
  const line = wrapper.findAll('[data-testid="credit-memo-line"]')[index]
  await selectCombo(line.get('[data-testid="credit-memo-line-account"]'), values.account)
  await line.get('[data-testid="credit-memo-line-description"]').setValue(values.description)
  await line.get('[data-testid="credit-memo-line-quantity"]').setValue(values.quantity)
  await line.get('[data-testid="credit-memo-line-unit-price"]').setValue(values.price)
  if (values.tax !== undefined) await selectCombo(line.get('[data-testid="credit-memo-line-tax"]'), values.tax)
}

describe('CreditMemosView', () => {
  it('posts a credit memo with a negative quantity at its net total', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    await selectCombo(wrapper.get('[data-testid="credit-memo-customer"]'), '9')

    const rows = [
      ['4000', 'Premium service', '1', '995.00'],
      ['4100', 'Standard service', '-1', '195.00'],
      ['2200', 'GST', '1', '40.00'],
      ['4900', 'Card processing fee', '1', '20.16'],
    ] as const
    for (let i = 0; i < rows.length; i += 1) {
      if (i > 0) await wrapper.get('[data-testid="add-credit-memo-line"]').trigger('click')
      const [accountId, description, quantity, price] = rows[i]
      await fillLine(wrapper, i, { account: accountId, description, quantity, price, tax: '' })
    }
    await flushPromises()

    expect(wrapper.get('[data-testid="credit-memo-subtotal"]').text()).toBe('860.16')
    expect(wrapper.get('[data-testid="credit-memo-tax"]').text()).toBe('0.00')
    expect(wrapper.get('[data-testid="credit-memo-total"]').text()).toBe('860.16')

    await wrapper.get('[data-testid="post-credit-memo"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.createCreditMemo).toHaveBeenCalledWith('acme', {
      contact_id: 9,
      credit_memo_no: 'CM-000010',
      credit_memo_date: todayDateString(),
      memo: '',
      lines: [
        { account_id: 4000, description: 'Premium service', quantity: '1', unit_price_cents: 99500, line_tax_cents: 0 },
        { account_id: 4100, description: 'Standard service', quantity: '-1', unit_price_cents: 19500, line_tax_cents: 0 },
        { account_id: 2200, description: 'GST', quantity: '1', unit_price_cents: 4000, line_tax_cents: 0 },
        { account_id: 4900, description: 'Card processing fee', quantity: '1', unit_price_cents: 2016, line_tax_cents: 0 },
      ],
    })
    expect(fake.runCreditMemoAction).toHaveBeenCalledWith('acme', 8, 'post', undefined)
  })

  it('refuses to save a credit memo whose lines net to zero', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    await selectCombo(wrapper.get('[data-testid="credit-memo-customer"]'), '9')
    await fillLine(wrapper, 0, { account: '4000', description: 'Plus', quantity: '1', price: '100.00', tax: '' })
    await wrapper.get('[data-testid="add-credit-memo-line"]').trigger('click')
    await fillLine(wrapper, 1, { account: '4000', description: 'Minus', quantity: '-2', price: '50.00', tax: '' })

    await wrapper.get('[data-testid="credit-memo-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain(CREDIT_MEMO_TOTAL_ERROR)
    expect(fake.createCreditMemo).not.toHaveBeenCalled()
  })

  it('refuses to post a credit memo whose tax-inclusive total is below zero', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    await selectCombo(wrapper.get('[data-testid="credit-memo-customer"]'), '9')
    await fillLine(wrapper, 0, { account: '4000', description: 'Plus', quantity: '1', price: '100.00', tax: '' })
    await wrapper.get('[data-testid="add-credit-memo-line"]').trigger('click')
    await fillLine(wrapper, 1, { account: '4000', description: 'Minus', quantity: '-1', price: '95.00', tax: '-11.40' })
    await flushPromises()

    expect(wrapper.get('[data-testid="credit-memo-total"]').text()).toBe('-6.40')
    await wrapper.get('[data-testid="post-credit-memo"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain(CREDIT_MEMO_TOTAL_ERROR)
    expect(fake.createCreditMemo).not.toHaveBeenCalled()
    expect(fake.runCreditMemoAction).not.toHaveBeenCalled()
  })

  it('updates a posted credit memo in place with the lease', async () => {
    const fake = makeFake()
    const locks = { acquire: vi.fn(async () => ({ acquired: true, enabled: true, token: 'lease', version: '1', noun: 'credit memo' })), heartbeat: vi.fn(async () => ({ status: 'held', version: '1' })), release: vi.fn(async () => undefined) }
    const { wrapper } = await mountView(fake, '/acme/sales/credit-memos/8/edit', locks)
    await wrapper.get('[data-testid="credit-memo-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()
    expect(fake.updateCreditMemo).toHaveBeenCalledWith('acme', 8, expect.any(Object), { token: 'lease', version: '1' })
  })

  it('lists, opens detail and refunds a posted credit memo', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/sales/credit-memos')
    expect(wrapper.text()).toContain('CM-000001')

    const locks = { acquire: vi.fn(async () => ({ acquired: true, enabled: true, token: 'lease', version: '1', noun: 'credit memo' })), heartbeat: vi.fn(async () => ({ status: 'held', version: '1' })), release: vi.fn(async () => undefined) }
    const { wrapper: detail } = await mountView(fake, '/acme/sales/credit-memos/8', locks)
    expect(detail.text()).toContain('CM-000008')
    await detail.get('[data-testid="refund-credit-memo"]').trigger('click')
    await flushPromises()
    await detail.get('dialog').trigger('cancel')
    expect(detail.find('[data-testid="refund-form"]').exists()).toBe(false)
    await detail.get('[data-testid="refund-credit-memo"]').trigger('click')
    await flushPromises()
    await detail.get('[data-testid="refund-form"]').trigger('submit')
    await flushPromises()
    expect(fake.refundCreditMemo).toHaveBeenCalledWith('acme', 8, expect.objectContaining({
      method: 'card', amount_cents: 86016,
    }), { token: 'lease', version: '1' })
  })
})
