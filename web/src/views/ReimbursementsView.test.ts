// @vitest-environment happy-dom
import { chooseCombo } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString } from '@/accounting/api'
import type { DocumentsApi, ReimbursementOptions, ReimbursementResult, ReimbursementSummary } from '@/documents/api'
import { DocumentsApiError } from '@/documents/api'
import { en } from '@/i18n/en'
import ReimbursementsView from './ReimbursementsView.vue'

afterEach(() => { vi.clearAllMocks() })

function summary(overrides: Partial<ReimbursementSummary> = {}): ReimbursementSummary {
  return {
    id: 1,
    record_id: 'rec-r-1',
    contact_id: 5,
    contact_name: 'Dana Employee',
    bill_no: 'REIM-000001',
    bill_date: '2026-07-01',
    due_date: '2026-07-31',
    status: 'draft',
    subtotal_cents: 10000,
    tax_cents: 500,
    total_cents: 10500,
    amount_paid_cents: 0,
    balance_cents: 10500,
    memo: 'Travel',
    updated: '2026-07-01 00:00:00.000Z',
    ...overrides,
  }
}

function options(): ReimbursementOptions {
  return {
    today: todayDateString(),
    next_number: 'REIM-000010',
    company_currency_code: 'USD',
    employees: [{ id: 5, name: 'Dana Employee' }],
    expense_accounts: [{ id: 6, code: '6000', name: 'Travel', type: 'expense', subtype: 'expense' }],
    payment_accounts: [{ id: 1, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank' }],
    tax_codes: [{ id: 9, code: 'STX', rate: '5.0000', is_active: true, applies_to: 'both' }],
    payment_methods: [{ id: 2, name: 'Cheque' }],
  }
}

const DETAIL: ReimbursementResult = {
  ...summary({ id: 8, record_id: 'rec-r-8', bill_no: 'REIM-000008', status: 'posted', amount_paid_cents: 0 }),
  contact_id: 5,
  journal_entry_id: 44,
  lines: [{ id: 1, account_id: 6, description: 'Mileage', quantity: '1', unit_price_cents: 10000, line_subtotal_cents: 10000, line_tax_cents: 500, line_total_cents: 10500, line_order: 0 }],
}

function makeFake() {
  const listReimbursements = vi.fn(async () => ({ items: [summary()] }))
  const getReimbursement = vi.fn(async () => DETAIL)
  const getReimbursementOptions = vi.fn(async () => options())
  const createReimbursement = vi.fn(async () => ({ ...DETAIL, status: 'draft', journal_entry_id: undefined }))
  const updateReimbursement = vi.fn(async () => DETAIL)
  const runReimbursementAction = vi.fn(async (_slug: string, id: number, action: string) => ({
    ...DETAIL, id, status: action === 'post' ? 'posted' : 'voided',
  }))
  const payReimbursement = vi.fn(async () => ({
    id: 21, contact_id: 5, payment_type: 'employee_reimbursement', payment_no: 'PAY-000021',
    payment_date: todayDateString(), paid_from_account_id: 1, reference: '', amount_cents: 4000,
    memo: '', status: 'posted', applications: [{ bill_id: 8, amount_cents: 4000 }], updated: '',
  }))
  const deleteReimbursement = vi.fn(async () => undefined)
  const api = {
    listReimbursements, getReimbursement, getReimbursementOptions, createReimbursement,
    updateReimbursement, runReimbursementAction, payReimbursement, deleteReimbursement,
  } as unknown as DocumentsApi
  return { api, listReimbursements, getReimbursement, getReimbursementOptions, createReimbursement, updateReimbursement, runReimbursementAction, payReimbursement, deleteReimbursement }
}

function locks(acquired = true) {
  return {
    acquire: vi.fn(async () => acquired
      ? { acquired: true, enabled: true, token: 'lease', version: '1', noun: 'bill' }
      : { acquired: false, enabled: true, noun: 'bill', message: 'This reimbursement is being edited by someone else.' }),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '1' })),
    release: vi.fn(async () => undefined),
  }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/reimbursements', lockApi?: unknown) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/reimbursements', name: 'reimbursements', component: ReimbursementsView },
      { path: '/:company/reimbursements/create', name: 'reimbursements-create', component: ReimbursementsView },
      { path: '/:company/reimbursements/:id', name: 'reimbursements-show', component: ReimbursementsView },
      { path: '/:company/reimbursements/:id/edit', name: 'reimbursements-edit', component: ReimbursementsView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(ReimbursementsView, {
    props: { api: fake.api, ...(lockApi ? { locks: lockApi as never } : {}) },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('ReimbursementsView', () => {
  it('updates reimbursement search as the user types', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    vi.useFakeTimers()
    try {
      await wrapper.get('[aria-label="Search reimbursements"]').setValue('Dana')
      await vi.advanceTimersByTimeAsync(300)
      expect(fake.listReimbursements).toHaveBeenLastCalledWith('acme', {
        q: 'Dana', status: undefined, page: 1, per_page: 25,
      })
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('lists reimbursements with totals and balances', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    expect(fake.listReimbursements).toHaveBeenCalledWith('acme', {
      q: undefined,
      status: undefined,
      page: 1,
      per_page: 25,
    })
    expect(wrapper.text()).toContain('REIM-000001')
    expect(wrapper.text()).toContain('Dana Employee')
    expect(wrapper.text()).toContain('105.00')
  })

  it.each([
    ['reimbursement-line-tax-code', 'reimbursement-line-tax-override'],
    ['reimbursement-line-secondary-tax', 'reimbursement-line-secondary-tax-override'],
  ])('clears a discarded override when reselecting %s', async (taxId, overrideId) => {
    const fake = makeFake()
    const base = options()
    fake.getReimbursementOptions.mockResolvedValue({
      ...base,
      tax_codes: [...base.tax_codes, { ...base.tax_codes[0]!, id: 10, code: 'ALT' }],
    })
    const { wrapper } = await mountView(fake, '/acme/reimbursements/create')
    const tax = wrapper.get(taxId.endsWith('-secondary-tax') ? '[aria-label="Second tax"]' : `[data-testid="${taxId}"]`)
    await chooseCombo(tax, 9)
    await wrapper.get(`[data-testid="${overrideId}"]`).setValue('4.25')
    await chooseCombo(tax, 10)
    await chooseCombo(tax, 9)
    expect(wrapper.get<HTMLInputElement>(`[data-testid="${overrideId}"]`).element.value).toBe('')
  })

  it('tabs from the second tax into the new line description', async () => {
    const { wrapper } = await mountView(makeFake(), '/acme/reimbursements/create')
    document.body.append(wrapper.element)
    await wrapper.get('[aria-label="Second tax"]').trigger('keydown', { key: 'Tab' })
    const fields = wrapper.findAll('[data-testid="reimbursement-line-description"]')
    expect(fields).toHaveLength(2)
    expect(document.activeElement).toBe(fields[1]!.element)
    wrapper.unmount()
  })

  it('creates a reimbursement with an employee and taxed expense lines', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/reimbursements/create')
    await chooseCombo(wrapper.get('[data-testid="reimbursement-employee"]'), '5')
    await chooseCombo(wrapper.get('[data-testid="reimbursement-line-account"]'), '6')
    await wrapper.get('[data-testid="reimbursement-line-description"]').setValue('Mileage')
    await wrapper.get('[data-testid="reimbursement-line-quantity"]').setValue('1')
    await wrapper.get('[data-testid="reimbursement-line-unit-price"]').setValue('100.00')
    await chooseCombo(wrapper.get('[data-testid="reimbursement-line-tax-code"]'), '9')
    await flushPromises()
    await wrapper.get('[data-testid="reimbursement-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createReimbursement).toHaveBeenCalledWith('acme', expect.objectContaining({
      contact_id: 5,
      lines: [expect.objectContaining({
        account_id: 6, description: 'Mileage', quantity: '1', unit_price_cents: 10000, tax_code_id: 9, line_tax_cents: 0,
      })],
    }))
  })

  it('hides Pay employee when the member cannot reach Vendors', async () => {
    const fake = makeFake()
    fake.getReimbursementOptions.mockResolvedValueOnce({ ...options(), can_pay: false })
    const { wrapper } = await mountView(fake, '/acme/reimbursements/8', locks(true))

    expect(wrapper.text()).toContain('Dana Employee')
    expect(wrapper.findAll('button').some((button) => button.text() === 'Pay employee')).toBe(false)
  })

  it('posts a draft and pays a partial amount with the edit lease', async () => {
    const fake = makeFake()
    const lease = locks(true)
    const { wrapper } = await mountView(fake, '/acme/reimbursements/8', lease)

    await wrapper.findAll('button').find((button) => button.text() === 'Pay employee')!.trigger('click')
    expect(wrapper.find('[data-testid="reimbursement-pay-form"]').exists()).toBe(true)
    await wrapper.get('dialog[aria-label="Pay reimbursement"]').trigger('cancel')
    expect(wrapper.find('[data-testid="reimbursement-pay-form"]').exists()).toBe(false)
    expect(fake.payReimbursement).not.toHaveBeenCalled()
    await wrapper.findAll('button').find((button) => button.text() === 'Pay employee')!.trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="reimbursement-pay-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(lease.acquire).toHaveBeenCalledWith('acme', 'bills', 'rec-r-8', false)
    expect(fake.payReimbursement).toHaveBeenCalledWith('acme', 8, expect.objectContaining({
      paid_from_account_id: 1, amount_cents: 10500,
    }), { token: 'lease', version: '1' })
  })

  it('updates a posted reimbursement in place with the lease', async () => {
    const fake = makeFake()
    const lease = locks(true)
    const { wrapper } = await mountView(fake, '/acme/reimbursements/8/edit', lease)
    await wrapper.get('[data-testid="reimbursement-line-unit-price"]').setValue('150.00')
    await flushPromises()
    await wrapper.get('[data-testid="reimbursement-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()
    expect(lease.acquire).toHaveBeenCalledWith('acme', 'bills', 'rec-r-8', false)
    expect(fake.updateReimbursement).toHaveBeenCalledWith('acme', 8, expect.objectContaining({
      contact_id: 5,
      memo: 'Travel',
      lines: [expect.objectContaining({ unit_price_cents: 15000 })],
    }), { token: 'lease', version: '1' })
  })

  it('surfaces a 423 lease message and a 409 conflict', async () => {
    const fake = makeFake()
    const held = locks(false)
    const { wrapper } = await mountView(fake, '/acme/reimbursements/8', fake.api && held)
    await wrapper.findAll('button').find((button) => button.text() === 'Pay employee')!.trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="reimbursement-pay-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('being edited')

    fake.payReimbursement.mockRejectedValueOnce(new DocumentsApiError(409, 'Someone else changed this reimbursement.'))
    const allowed = locks(true)
    const { wrapper: other } = await mountView(fake, '/acme/reimbursements/8', allowed)
    await other.findAll('button').find((button) => button.text() === 'Pay employee')!.trigger('click')
    await flushPromises()
    await other.get('[data-testid="reimbursement-pay-form"]').trigger('submit')
    await flushPromises()
    expect(other.text()).toContain('Someone else changed this reimbursement.')
  })
})
