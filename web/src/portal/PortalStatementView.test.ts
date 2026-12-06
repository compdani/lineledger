// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { PortalApi, PortalStatement } from './api'
import PortalStatementView from './PortalStatementView.vue'

const STATEMENT: PortalStatement = {
  customer: { id: 501, name: 'Northwind Traders', email: 'buyer@northwind.test' },
  company: { name: 'Portal Co', slug: 'acme', currency_code: 'USD' },
  start: '2026-01-01',
  end: '2026-12-31',
  opening_cents: 500,
  period_debit_cents: 10000,
  period_credit_cents: 3000,
  closing_cents: 7500,
  lines: [
    {
      date: '2026-01-15',
      type: 'Invoice',
      doc_no: 'INV-OPEN',
      memo: 'Invoice INV-OPEN',
      debit_cents: 10000,
      credit_cents: 0,
      running_cents: 10500,
    },
    {
      date: '2026-02-01',
      type: 'Receipt',
      doc_no: 'REC-1',
      memo: 'Receipt',
      debit_cents: 0,
      credit_cents: 3000,
      running_cents: 7500,
    },
  ],
}

function makeApi(statement: PortalStatement | Error = STATEMENT) {
  const getCustomerStatement = vi.fn(async (_slug: string, start?: string, end?: string) => {
    if (statement instanceof Error) throw statement
    return {
      ...statement,
      start: start || statement.start,
      end: end || statement.end,
    }
  })
  const customerStatementPDF = vi.fn(async () => new Blob(['%PDF-1.4'], { type: 'application/pdf' }))
  const api = { getCustomerStatement, customerStatementPDF } as unknown as PortalApi
  return { api, getCustomerStatement, customerStatementPDF }
}

async function mountStatement(api: PortalApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/pay/:company', name: 'customer-home', component: { template: '<div />' } },
      { path: '/pay/:company/statement', name: 'customer-statement', component: { template: '<div />' } },
    ],
  })
  await router.push('/pay/acme/statement')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(PortalStatementView, {
    props: { slug: 'acme', api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return wrapper
}

afterEach(() => vi.restoreAllMocks())

describe('portal statement', () => {
  it('renders the opening balance, activity rows and closing balance', async () => {
    const fake = makeApi()
    const wrapper = await mountStatement(fake.api)

    expect(fake.getCustomerStatement).toHaveBeenCalledWith('acme', '', '')
    expect(wrapper.text()).toContain('Northwind Traders')
    expect(wrapper.get('[data-testid="portal-statement-opening"]').text()).toBe('5.00')
    const rows = wrapper.findAll('[data-testid="portal-statement-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('2026-01-15')
    expect(rows[0].text()).toContain('INV-OPEN')
    expect(rows[0].text()).toContain('100.00')
    expect(rows[1].text()).toContain('REC-1')
    expect(rows[1].text()).toContain('30.00')
    expect(rows[1].text()).toContain('75.00')
    expect(wrapper.get('[data-testid="portal-statement-closing"]').text()).toBe('75.00')
    expect((wrapper.get('[data-testid="portal-statement-start"]').element as HTMLInputElement).value).toBe('2026-01-01')
    expect((wrapper.get('[data-testid="portal-statement-end"]').element as HTMLInputElement).value).toBe('2026-12-31')
  })

  it('reloads the statement when the date range changes', async () => {
    const fake = makeApi()
    const wrapper = await mountStatement(fake.api)

    const startInput = wrapper.get('[data-testid="portal-statement-start"]')
    const endInput = wrapper.get('[data-testid="portal-statement-end"]')
    await startInput.setValue('2026-02-01')
    await endInput.setValue('2026-02-28')
    await nextTick()
    await startInput.trigger('change')
    await flushPromises()

    expect(fake.getCustomerStatement).toHaveBeenLastCalledWith('acme', '2026-02-01', '2026-02-28')
  })

  it('shows an empty state for a range with no activity', async () => {
    const fake = makeApi({ ...STATEMENT, lines: [], opening_cents: 0, closing_cents: 0 })
    const wrapper = await mountStatement(fake.api)

    expect(wrapper.get('[data-testid="portal-statement-empty"]').text()).toBe('No transactions in this range.')
    expect(wrapper.get('[data-testid="portal-statement-closing"]').text()).toBe('0.00')
  })

  it('shows an error when the statement cannot load', async () => {
    const fake = makeApi(new Error('offline'))
    const wrapper = await mountStatement(fake.api)

    expect(wrapper.get('[data-testid="portal-statement-error"]').text()).toBe('Could not load the statement.')
    expect(wrapper.find('[data-testid="portal-statement-table"]').exists()).toBe(false)
  })

  it('downloads the statement PDF for the selected dates', async () => {
    const fake = makeApi()
    const wrapper = await mountStatement(fake.api)
    const createObjectURL = vi.fn(() => 'blob:statement')
    Object.defineProperty(URL, 'createObjectURL', { value: createObjectURL, configurable: true })
    Object.defineProperty(URL, 'revokeObjectURL', { value: vi.fn(), configurable: true })
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    await wrapper.get('[data-testid="portal-statement-pdf"]').trigger('click')
    await flushPromises()

    expect(fake.customerStatementPDF).toHaveBeenCalledWith('acme', '2026-01-01', '2026-12-31')
    expect(createObjectURL).toHaveBeenCalled()
    expect(click).toHaveBeenCalled()
  })
})
