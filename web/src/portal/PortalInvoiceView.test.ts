// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { PortalApi, PortalInvoiceDetail } from './api'
import PortalInvoiceView from './PortalInvoiceView.vue'

const DETAIL: PortalInvoiceDetail = {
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
  customer_po: 'PO-9',
  payment_instructions: 'Pay by e-transfer to billing@portal.test.',
  payments_enabled: false,
  lines: [
    {
      description: 'Install panel',
      quantity: '1.0000',
      unit_price_cents: 6000,
      line_subtotal_cents: 6000,
      line_tax_cents: 0,
      line_total_cents: 6000,
    },
    {
      description: 'Service visit',
      quantity: '2.5000',
      unit_price_cents: 1200,
      line_subtotal_cents: 3000,
      line_tax_cents: 1000,
      line_total_cents: 4000,
    },
  ],
}

function makeApi(detail: PortalInvoiceDetail | Error = DETAIL) {
  const getCustomerInvoice = vi.fn(async () => {
    if (detail instanceof Error) throw detail
    return detail
  })
  const customerInvoicePDF = vi.fn(async () => new Blob(['%PDF-1.4'], { type: 'application/pdf' }))
  const api = { getCustomerInvoice, customerInvoicePDF } as unknown as PortalApi
  return { api, getCustomerInvoice, customerInvoicePDF }
}

async function mountInvoice(api: PortalApi, id = '41') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/pay/:company', name: 'customer-home', component: { template: '<div />' } },
      { path: '/pay/:company/pay', name: 'customer-pay', component: { template: '<div />' } },
      { path: '/pay/:company/invoices/:invoice', name: 'customer-invoice', component: { template: '<div />' } },
    ],
  })
  await router.push(`/pay/acme/invoices/${id}`)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(PortalInvoiceView, {
    props: { slug: 'acme', api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return wrapper
}

afterEach(() => vi.restoreAllMocks())

describe('portal invoice detail', () => {
  it('links an eligible open invoice to the portal pay page', async () => {
    const fake = makeApi({ ...DETAIL, payments_enabled: true })
    const wrapper = await mountInvoice(fake.api)

    expect(wrapper.get('[data-testid="portal-invoice-pay"]').attributes('href')).toBe('/pay/acme/pay')
  })

  it('renders the invoice header, lines, totals and balance', async () => {
    const fake = makeApi()
    const wrapper = await mountInvoice(fake.api)

    expect(fake.getCustomerInvoice).toHaveBeenCalledWith('acme', '41')
    expect(wrapper.get('[data-testid="portal-invoice-heading"]').text()).toBe('Invoice INV-OPEN')
    expect(wrapper.text()).toContain('Issued 2026-01-15')
    expect(wrapper.text()).toContain('Due 2026-02-15')
    const rows = wrapper.findAll('[data-testid="portal-invoice-lines"] tbody tr')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Install panel')
    expect(rows[0].text()).toContain('60.00')
    expect(rows[1].text()).toContain('2.5')
    expect(rows[1].text()).toContain('12.00')
    expect(rows[1].text()).toContain('40.00')
    expect(wrapper.get('[data-testid="portal-invoice-balance"]').text()).toContain('70.00 USD')
    expect(wrapper.text()).toContain('Pay by e-transfer to billing@portal.test.')
    expect(wrapper.find('[data-testid="portal-invoice-pay"]').exists()).toBe(false)
  })

  it('hides payment instructions when the invoice has no balance', async () => {
    const paid = { ...DETAIL, balance_cents: 0, open: false, status: 'paid' }
    const fake = makeApi(paid)
    const wrapper = await mountInvoice(fake.api)

    expect(wrapper.find('[data-testid="portal-invoice-payment-instructions"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="portal-invoice-balance"]').text()).toContain('0.00 USD')
  })

  it('shows an error for a missing or foreign invoice', async () => {
    const fake = makeApi(new Error('not found'))
    const wrapper = await mountInvoice(fake.api, '999')

    expect(wrapper.get('[data-testid="portal-invoice-error"]').text()).toBe('Could not load this invoice.')
    expect(wrapper.find('[data-testid="portal-invoice-lines"]').exists()).toBe(false)
  })

  it('downloads the invoice PDF through the portal API', async () => {
    const fake = makeApi()
    const wrapper = await mountInvoice(fake.api)
    const open = vi.spyOn(window, 'open').mockReturnValue({ opener: null, location: { href: '' } } as unknown as Window)
    const createObjectURL = vi.fn(() => 'blob:invoice')
    Object.defineProperty(URL, 'createObjectURL', { value: createObjectURL, configurable: true })
    Object.defineProperty(URL, 'revokeObjectURL', { value: vi.fn(), configurable: true })

    await wrapper.get('[data-testid="portal-invoice-pdf"]').trigger('click')
    await flushPromises()

    expect(open).toHaveBeenCalled()
    expect(fake.customerInvoicePDF).toHaveBeenCalledWith('acme', '41')
  })
})
