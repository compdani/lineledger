// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString } from '@/accounting/api'
import type { AgingReport, DocumentsApi } from '@/documents/api'
import { en } from '@/i18n/en'
import AgingReportView from './AgingReportView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

const REPORT: AgingReport = {
  as_of: '2026-03-31',
  kind: 'receivable',
  rows: [
    {
      contact_id: 9,
      name: 'Acme Customer',
      current_cents: 10000,
      b1_30_cents: 2500,
      b31_60_cents: 1200,
      b61_90_cents: 0,
      b90_plus_cents: 300,
      total_cents: 14000,
    },
  ],
  totals: {
    current: 10000,
    b1_30: 2500,
    b31_60: 1200,
    b61_90: 0,
    b90_plus: 300,
    total: 14000,
  },
}

function makeFake() {
  const getAgingReport = vi.fn(async (_slug: string, _asOf: string, kind: 'receivable' | 'payable') => ({
    ...REPORT,
    kind,
  }))
  const api = {
    listInvoices: vi.fn(),
    createInvoice: vi.fn(),
    runInvoiceAction: vi.fn(),
    createCustomerReceipt: vi.fn(),
    runCustomerReceiptAction: vi.fn(),
    listBills: vi.fn(),
    createBill: vi.fn(),
    runBillAction: vi.fn(),
    createBillPayment: vi.fn(),
    runBillPaymentAction: vi.fn(),
    getAgingReport,
  } as unknown as DocumentsApi
  return { api, getAgingReport }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/reports/aging', name: 'reports-aging', component: AgingReportView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/reports/aging')
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(AgingReportView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper }
}

describe('AgingReportView', () => {
  it('defaults to today and shows receivable buckets with exact totals', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.getAgingReport).toHaveBeenCalledWith('acme', todayDateString(), 'receivable')
    expect((wrapper.get('[data-testid="aging-date"]').element as HTMLInputElement).value).toBe(
      todayDateString(),
    )

    const table = wrapper.get('[data-testid="aging-table"]').text()
    expect(table).toContain('Acme Customer')
    expect(table).toContain('100.00')
    expect(table).toContain('25.00')
    expect(table).toContain('12.00')
    expect(table).toContain('3.00')
    expect(table).toContain('140.00')

    const totals = wrapper.get('[data-testid="aging-totals"]').text()
    expect(totals).toContain('140.00')
  })

  it('switches to the payable schedule', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="aging-payable"]').trigger('click')
    await flushPromises()

    expect(fake.getAgingReport).toHaveBeenLastCalledWith('acme', todayDateString(), 'payable')
  })

  it('reloads for a chosen as-of date', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="aging-date"]').setValue('2026-01-31')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.getAgingReport).toHaveBeenLastCalledWith('acme', '2026-01-31', 'receivable')
  })

  it('shows an empty message when nothing is open', async () => {
    const fake = makeFake()
    fake.getAgingReport.mockResolvedValueOnce({
      ...REPORT,
      rows: [],
      totals: { current: 0, b1_30: 0, b31_60: 0, b61_90: 0, b90_plus: 0, total: 0 },
    })
    const { wrapper } = await mountView(fake)

    expect(wrapper.find('[data-testid="aging-table"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('No open balances as of this date.')
  })
})
