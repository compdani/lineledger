// @vitest-environment happy-dom
import { comboValue, selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString, type AccountSummary } from '@/accounting/api'
import EstimatesView from '@/views/EstimatesView.vue'
import type { ContactRecord } from '@/contacts/api'
import type { EstimateDetail, EstimateSummary, EstimatesApi } from '@/estimates/api'
import { en } from '@/i18n/en'
import type { TaxCodeRow } from '@/reference/api'

afterEach(() => {
  vi.clearAllMocks()
  vi.restoreAllMocks()
})

function account(id: number, code: string, name: string): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type: 'income',
    subtype: 'income',
    normal_balance: 'credit',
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
    is_customer: true,
    is_vendor: false,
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

function taxCode(id: number, code: string, rate: string): TaxCodeRow {
  return {
    id,
    record_id: `tc_${id}`,
    code,
    name: `${code} ${rate}%`,
    rate,
    agency_id: 1,
    applies_to: 'both',
    is_recoverable: true,
    is_active: true,
  }
}

function estimate(overrides: Partial<EstimateDetail> = {}): EstimateDetail {
  return {
    id: 1,
    contact_id: 4,
    contact_name: 'Acme Corp',
    estimate_no: 'EST-000001',
    estimate_date: '2026-05-01',
    expires_on: '2026-05-31',
    customer_po: 'PO-9',
    status: 'pending',
    effective_status: 'pending',
    subtotal_cents: 10000,
    tax_cents: 500,
    total_cents: 10500,
    memo: 'Quote memo',
    customer_message: 'Thanks!',
    updated: '2026-05-01 00:00:00.000Z',
    lines: [
      {
        id: 11,
        account_id: 5,
        tax_code_id: 7,
        description: 'Service A',
        quantity: '1',
        unit_price_cents: 10000,
        line_discount_cents: 0,
        line_subtotal_cents: 10000,
        line_tax_cents: 500,
        secondary_tax_cents: 0,
        line_total_cents: 10500,
        line_order: 0,
      },
    ],
    ...overrides,
  }
}

function summary(overrides: Partial<EstimateSummary> = {}): EstimateSummary {
  const { lines: _lines, ...rest } = estimate(overrides)
  return rest
}

function makeFake(items: EstimateSummary[] = [summary()]) {
  const listEstimates = vi.fn(async () => ({ items }))
  const getEstimate = vi.fn(async (_slug: string, id: number) => estimate({ id }))
  const createEstimate = vi.fn(async (_slug: string, payload: { estimate_no?: string }) =>
    estimate({ id: 99, estimate_no: payload.estimate_no ?? 'EST-000099' }))
  const updateEstimate = vi.fn(async (_slug: string, id: number) => estimate({ id }))
  const deleteEstimate = vi.fn(async () => undefined)
  const runEstimateAction = vi.fn(async () => ({}))
  const api = {
    listEstimates,
    getEstimate,
    createEstimate,
    updateEstimate,
    deleteEstimate,
    runEstimateAction,
  } as EstimatesApi
  const contacts = {
    listContacts: vi.fn(async () => ({ items: [contact(4, 'Acme Corp'), contact(6, 'Beta Corp')], next_after: null })),
  }
  const accounts = {
    listAllAccounts: vi.fn(async () => [account(5, '4000', 'Sales'), account(6, '4100', 'Other sales')]),
  }
  const catalog = {
    listAllItems: vi.fn(async () => [
      {
        id: 21,
        name: 'Consulting',
        description: 'Advisory work',
        active: true,
        income_account_id: 5,
        default_price_cents: 12000,
        default_tax_code_id: 7,
        default_secondary_tax_code_id: null,
        track_inventory: false,
      },
    ]),
  }
  const taxCodesApi = {
    get: vi.fn(async () => ({ kind: 'tax-codes' as const, items: [taxCode(7, 'GST', '5')] })),
  }
  return { api, contacts, accounts, catalog, taxCodesApi, listEstimates, getEstimate, createEstimate, updateEstimate, deleteEstimate, runEstimateAction }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/estimates') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/estimates', name: 'estimates', component: EstimatesView },
      { path: '/:company/estimates/create', name: 'estimates-create', component: EstimatesView },
      { path: '/:company/estimates/:id', name: 'estimates-show', component: EstimatesView },
      { path: '/:company/estimates/:id/edit', name: 'estimates-edit', component: EstimatesView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(EstimatesView, {
    props: {
      api: fake.api,
      contacts: fake.contacts,
      accounts: fake.accounts,
      catalog: fake.catalog as never,
      taxCodesApi: fake.taxCodesApi as never,
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('EstimatesView', () => {
  it('lists estimates with status, expiry, and exact totals', async () => {
    const fake = makeFake([
      summary({ id: 1, estimate_no: 'EST-000001', status: 'pending', effective_status: 'expired' }),
      summary({ id: 2, estimate_no: 'EST-000002', status: 'accepted', effective_status: 'accepted', total_cents: 20000 }),
    ])
    const { wrapper } = await mountView(fake)

    expect(fake.listEstimates).toHaveBeenCalledWith('acme', { search: '', status: 'all', page: 1, per_page: 25 })
    const table = wrapper.get('[data-testid="estimate-table"]').text()
    expect(table).toContain('EST-000001')
    expect(table).toContain('Acme Corp')
    expect(table).toContain('2026-05-31')
    expect(table).toContain('105.00')
    expect(wrapper.get('[data-testid="estimate-status-1"]').text()).toBe('Expired')
    expect(wrapper.get('[data-testid="estimate-status-2"]').text()).toBe('Accepted')
  })

  it('filters by status and search text', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="estimate-search"]').setValue('acme')
    await wrapper.get('[data-testid="estimate-status-filter"]').setValue('accepted')
    await wrapper.get('[data-testid="estimate-status-filter"]').trigger('change')
    await flushPromises()
    expect(fake.listEstimates).toHaveBeenLastCalledWith('acme', { search: 'acme', status: 'accepted', page: 1, per_page: 25 })
  })

  it('creates an estimate with a discount and tax', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake, '/acme/estimates/create')

    expect((wrapper.get('[data-testid="estimate-date"]').element as HTMLInputElement).value).toBe(todayDateString())
    await selectCombo(wrapper.get('[data-testid="estimate-customer"]'), '4')
    await selectCombo(wrapper.get('[data-testid="estimate-line-account"]'), '5')
    await wrapper.get('[data-testid="estimate-line-description"]').setValue('Discounted service')
    await wrapper.get('[data-testid="estimate-line-quantity"]').setValue('2')
    await wrapper.get('[data-testid="estimate-line-unit-price"]').setValue('100.00')
    await wrapper.get('[data-testid="estimate-line-discount"]').setValue('10')
    await selectCombo(wrapper.get('[data-testid="estimate-line-tax"]'), '7')
    await flushPromises()

    // Gross 20,000; 10% discount 2,000; net 18,000; 5% tax 900.
    expect(wrapper.get('[data-testid="estimate-subtotal"]').text()).toBe('180.00')
    expect(wrapper.get('[data-testid="estimate-tax"]').text()).toBe('9.00')
    expect(wrapper.get('[data-testid="estimate-total"]').text()).toBe('189.00')

    await wrapper.get('[data-testid="estimate-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()
    expect(fake.createEstimate).toHaveBeenCalledWith('acme', {
      contact_id: 4,
      estimate_date: todayDateString(),
      customer_po: '',
      memo: '',
      customer_message: '',
      lines: [
        {
          account_id: 5,
          description: 'Discounted service',
          quantity: '2',
          unit_price_cents: 10000,
          line_discount_pct: '10',
          tax_code_id: 7,
        },
      ],
    })
    expect(router.currentRoute.value.name).toBe('estimates-show')
  })

  it('loads an estimate into the edit form and saves it in place', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/estimates/1/edit')

    expect(fake.getEstimate).toHaveBeenCalledWith('acme', 1)
    expect((wrapper.get('[data-testid="estimate-number"]').element as HTMLInputElement).value).toBe('EST-000001')
    expect(comboValue(wrapper.get('[data-testid="estimate-customer"]'))).toBe('4')
    expect((wrapper.get('[data-testid="estimate-line-description"]').element as HTMLInputElement).value).toBe('Service A')

    await wrapper.get('[data-testid="estimate-memo"]').setValue('Revised memo')
    await wrapper.get('[data-testid="estimate-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()
    expect(fake.updateEstimate).toHaveBeenCalledWith('acme', 1, expect.objectContaining({
      contact_id: 4,
      estimate_no: 'EST-000001',
      memo: 'Revised memo',
      lines: [expect.objectContaining({ account_id: 5, quantity: '1', unit_price_cents: 10000, tax_code_id: 7 })],
    }))
    expect(fake.createEstimate).not.toHaveBeenCalled()
  })

  it('converts a pending estimate to an invoice and to a sales order', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/estimates/1')

    await wrapper.get('[data-testid="estimate-actions-menu"]').trigger('click')
    expect(wrapper.find('[data-testid="edit-estimate"]').exists()).toBe(true)
    await wrapper.get('[data-testid="estimate-actions-menu"]').trigger('click')
    await wrapper.get('[data-testid="convert-estimate"]').trigger('click')
    await flushPromises()
    expect(fake.runEstimateAction).toHaveBeenCalledWith('acme', 1, 'convert')
    expect(wrapper.get('[role="status"]').text()).toContain('converted to an invoice')

    await wrapper.get('[data-testid="estimate-actions-menu"]').trigger('click')
    await wrapper.get('[data-testid="convert-estimate-to-order"]').trigger('click')
    await flushPromises()
    expect(fake.runEstimateAction).toHaveBeenCalledWith('acme', 1, 'convert-to-sales-order')
  })

  it('accepts and rejects a pending estimate', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/estimates/1')

    await wrapper.get('[data-testid="estimate-actions-menu"]').trigger('click')
    await wrapper.get('[data-testid="accept-estimate"]').trigger('click')
    await flushPromises()
    expect(fake.runEstimateAction).toHaveBeenCalledWith('acme', 1, 'accept')
    expect(wrapper.get('[role="status"]').text()).toContain('Estimate accepted')

    await wrapper.get('[data-testid="estimate-actions-menu"]').trigger('click')
    await wrapper.get('[data-testid="reject-estimate"]').trigger('click')
    await flushPromises()
    expect(fake.runEstimateAction).toHaveBeenCalledWith('acme', 1, 'reject')
  })

  it('hides edit and conversion once an estimate is converted, and deletes a draft', async () => {
    const fake = makeFake()
    fake.getEstimate.mockResolvedValue(estimate({
      id: 1,
      status: 'converted',
      effective_status: 'converted',
      converted_invoice_id: 77,
      converted_sales_order_id: undefined,
    }))
    const { wrapper } = await mountView(fake, '/acme/estimates/1')
    await wrapper.get('[data-testid="estimate-actions-menu"]').trigger('click')
    expect(wrapper.find('[data-testid="edit-estimate"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="convert-estimate"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="delete-estimate"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="estimate-show"]').text()).toContain('Invoice #77')

    const confirm = vi.fn(() => true)
    window.confirm = confirm as never
    fake.getEstimate.mockResolvedValue(estimate({ id: 1, status: 'pending', effective_status: 'pending' }))
    const next = await mountView(fake, '/acme/estimates/1')
    await next.wrapper.get('[data-testid="estimate-actions-menu"]').trigger('click')
    await next.wrapper.get('[data-testid="delete-estimate"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(fake.deleteEstimate).toHaveBeenCalledWith('acme', 1)
    expect(next.router.currentRoute.value.name).toBe('estimates')
  })
})
