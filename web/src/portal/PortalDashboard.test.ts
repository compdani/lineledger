// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { PortalApi, PortalInvoice, PortalInvoiceListResponse } from './api'
import PortalDashboard from './PortalDashboard.vue'

const OPEN_INVOICE: PortalInvoice = {
  id: 41,
  invoice_no: 'INV-OPEN',
  invoice_date: '2026-01-15',
  due_date: '2026-02-15',
  status: 'posted',
  subtotal_cents: 9000,
  tax_cents: 1000,
  total_cents: 10000,
  amount_paid_cents: 2000,
  reconciled_cents: 1000,
  balance_cents: 7000,
  currency_code: 'USD',
  open: true,
}

const PAID_INVOICE: PortalInvoice = {
  ...OPEN_INVOICE,
  id: 42,
  invoice_no: 'INV-PAID',
  status: 'paid',
  total_cents: 5000,
  amount_paid_cents: 5000,
  reconciled_cents: 0,
  balance_cents: 0,
  open: false,
}

function listResponse(items: PortalInvoice[] = [OPEN_INVOICE, PAID_INVOICE]): PortalInvoiceListResponse {
  return {
    customer: { id: 501, name: 'Northwind Traders', email: 'buyer@northwind.test' },
    company: { name: 'Portal Co', slug: 'acme', currency_code: 'USD' },
    items,
    total_due_cents: 7000,
    payments_enabled: false,
  }
}

function makeApi(response: PortalInvoiceListResponse | Error = listResponse()) {
  const listCustomerInvoices = vi.fn(async () => {
    if (response instanceof Error) throw response
    return response
  })
  const customerInvoicePDF = vi.fn(async () => new Blob(['%PDF-1.4'], { type: 'application/pdf' }))
  const api = {
    listCustomerInvoices,
    customerInvoicePDF,
  } as unknown as PortalApi
  return { api, listCustomerInvoices, customerInvoicePDF }
}

async function mountDashboard(api: PortalApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/pay/:company', name: 'customer-home', component: { template: '<div />' } },
      { path: '/pay/:company/pay', name: 'customer-pay', component: { template: '<div />' } },
      { path: '/pay/:company/invoices/:invoice', name: 'customer-invoice', component: { template: '<div />' } },
      { path: '/pay/:company/statement', name: 'customer-statement', component: { template: '<div />' } },
    ],
  })
  await router.push('/pay/acme')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(PortalDashboard, {
    props: { slug: 'acme', api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return wrapper
}

afterEach(() => vi.restoreAllMocks())

describe('portal dashboard', () => {
  it('links to Pay now for a connected account with a USD balance', async () => {
    const fake = makeApi({ ...listResponse(), payments_enabled: true, payable_cents: 7000 })
    const wrapper = await mountDashboard(fake.api)

    expect(wrapper.get('[data-testid="portal-pay-now"]').attributes('href')).toBe('/pay/acme/pay')
  })

  it('greets the customer and shows the total due with open invoices', async () => {
    const fake = makeApi()
    const wrapper = await mountDashboard(fake.api)

    expect(fake.listCustomerInvoices).toHaveBeenCalledWith('acme')
    expect(wrapper.text()).toContain('Hello, Northwind Traders')
    expect(wrapper.get('[data-testid="portal-total-due"]').text()).toContain('70.00')
    expect(wrapper.get('[data-testid="portal-total-due"]').text()).toContain('USD')
    const row = wrapper.get('[data-testid="portal-invoice-row-41"]').text()
    expect(row).toContain('INV-OPEN')
    expect(row).toContain('2026-01-15')
    expect(row).toContain('2026-02-15')
    expect(row).toContain('100.00')
    expect(row).toContain('70.00')
    expect(wrapper.find('[data-testid="portal-invoice-row-42"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="portal-pay-now"]').exists()).toBe(false)
  })

  it('shows paid invoices under the all-invoices filter', async () => {
    const fake = makeApi()
    const wrapper = await mountDashboard(fake.api)

    await wrapper.get('[data-testid="portal-filter-all"]').trigger('click')
    expect(wrapper.get('[data-testid="portal-invoice-row-42"]').text()).toContain('INV-PAID')
    await wrapper.get('[data-testid="portal-filter-open"]').trigger('click')
    expect(wrapper.find('[data-testid="portal-invoice-row-42"]').exists()).toBe(false)
  })

  it('shows the Laravel empty message when nothing is open', async () => {
    const fake = makeApi(listResponse([PAID_INVOICE]))
    const wrapper = await mountDashboard(fake.api)

    expect(wrapper.get('[data-testid="portal-invoices-empty"]').text()).toBe(
      'You have no open invoices. Thank you!',
    )
    expect(wrapper.get('[data-testid="portal-total-due"]').text()).toContain('70.00')
  })

  it('keeps the dashboard usable when invoices fail to load', async () => {
    const fake = makeApi(new Error('offline'))
    const wrapper = await mountDashboard(fake.api)

    expect(wrapper.get('[data-testid="portal-dashboard-error"]').text()).toBe(
      'Could not load this information. The rest of the page still works.',
    )
    expect(wrapper.find('[data-testid="portal-invoices-table"]').exists()).toBe(false)
  })

  it('downloads the invoice PDF through the portal API', async () => {
    const fake = makeApi()
    const wrapper = await mountDashboard(fake.api)
    const open = vi.spyOn(window, 'open').mockReturnValue({ opener: null, location: { href: '' } } as unknown as Window)
    const createObjectURL = vi.fn(() => 'blob:invoice')
    Object.defineProperty(URL, 'createObjectURL', { value: createObjectURL, configurable: true })
    Object.defineProperty(URL, 'revokeObjectURL', { value: vi.fn(), configurable: true })

    await wrapper.get('[data-testid="portal-invoice-pdf-41"]').trigger('click')
    await flushPromises()

    expect(open).toHaveBeenCalled()
    expect(fake.customerInvoicePDF).toHaveBeenCalledWith('acme', 41)
    expect(createObjectURL).toHaveBeenCalled()
  })
})
