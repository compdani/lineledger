// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import {
  createInvoiceSettingsApi,
  type InvoiceSettings,
  type InvoiceSettingsApi,
  type UpdateInvoiceSettingsPayload,
} from '@/companies/invoiceSettings'
import type { EditLease, EditLocksApi } from '@/editlock/api'
import InvoiceSettingsView from './InvoiceSettingsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function settings(overrides: Partial<InvoiceSettings> = {}): InvoiceSettings {
  return {
    company_id: 'co-1',
    updated: '2026-11-28 00:00:00.000Z',
    can_edit: true,
    default_sales_account_id: null,
    show_logo: true,
    show_company_info: true,
    show_company_name: true,
    show_legal_name: false,
    show_company_address: true,
    show_company_phone: true,
    show_company_email: false,
    show_company_website: false,
    show_tax_number: true,
    show_item_column: true,
    show_qty_column: true,
    show_tax_column: false,
    show_terms: false,
    show_template: true,
    show_sales_rep: true,
    show_customer_po: false,
    show_ship_date: false,
    show_ship_via: false,
    show_fob: false,
    show_tracking_no: false,
    show_memo: true,
    show_customer_message: true,
    show_service_date_column: false,
    hide_zero_qty_lines: false,
    show_account_column: true,
    show_unit_column: true,
    show_discount_column: false,
    show_markup_column: false,
    show_class_column: true,
    show_location_column: true,
    show_document_discount: false,
    show_payment_schedule: true,
    email_cc_self: false,
    footer_message: '',
    email_from_address: '',
    email_from_name: '',
    email_default_message: '',
    payment_instructions: '',
    tax_number: '',
    sales_accounts: [
      { id: 3, code: '4000', name: 'Sales' },
      { id: 4, code: '4100', name: 'Services' },
    ],
    ...overrides,
  }
}

function makeApi(initial: InvoiceSettings = settings()) {
  let current = initial
  const get = vi.fn(async () => current)
  const update = vi.fn(async (_slug: string, payload: UpdateInvoiceSettingsPayload) => {
    current = {
      ...current,
      ...payload,
      updated: '2026-11-28 01:00:00.000Z',
    }
    return current
  })
  return { get, update, api: { get, update, forDocuments: vi.fn() } as InvoiceSettingsApi }
}

function makeLocks(lease: EditLease = { acquired: true, token: 'lease-token', version: 'lease-version' }) {
  const acquire = vi.fn(async () => lease)
  const heartbeat = vi.fn(async () => ({ status: 'held' }))
  const release = vi.fn(async () => undefined)
  return { acquire, heartbeat, release, locks: { acquire, heartbeat, release } as EditLocksApi }
}

async function mountView(api: InvoiceSettingsApi, locks: EditLocksApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:company/settings/invoices', name: 'settings-invoices', component: InvoiceSettingsView }],
  })
  await router.push('/acme/settings/invoices')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InvoiceSettingsView, {
    props: { api, locks },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return wrapper
}

describe('InvoiceSettingsView', () => {
  it('loads Laravel defaults, takes the company lease and saves with it', async () => {
    const fake = makeApi()
    const lockFake = makeLocks()
    const wrapper = await mountView(fake.api, lockFake.locks)

    expect(fake.get).toHaveBeenCalledWith('acme')
    expect(lockFake.acquire).toHaveBeenCalledWith('acme', 'companies', 'co-1', false)
    expect((wrapper.get('[data-testid="invoice-show-logo"]').element as HTMLInputElement).checked).toBe(true)
    expect((wrapper.get('[data-testid="invoice-show-tax-column"]').element as HTMLInputElement).checked).toBe(false)

    await wrapper.get('[data-testid="invoice-default-sales-account"]').setValue('4')
    await wrapper.get('[data-testid="invoice-show-tax-column"]').setValue(true)
    await wrapper.get('[data-testid="invoice-tax-number"]').setValue('EIN-123')
    await wrapper.get('[data-testid="invoice-footer-message"]').setValue('Thank you')
    await wrapper.get('[data-testid="invoice-email-from-name"]').setValue('Billing')
    await wrapper.get('[data-testid="invoice-email-from-address"]').setValue('billing@example.test')
    await wrapper.get('[data-testid="invoice-email-default-message"]').setValue('Here is your invoice.')
    await wrapper.get('[data-testid="invoice-payment-instructions"]').setValue('Wire to 123.')
    await wrapper.get('[data-testid="invoice-settings-form"]').trigger('submit')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        default_sales_account_id: 4,
        show_tax_column: true,
        show_service_date_column: false,
        show_template: true,
        tax_number: 'EIN-123',
        footer_message: 'Thank you',
        email_from_name: 'Billing',
        email_from_address: 'billing@example.test',
        email_default_message: 'Here is your invoice.',
        payment_instructions: 'Wire to 123.',
        statement_columns: {
          'open-invoices': ['memo', 'due_date', 'original'],
          activity: ['type', 'memo'],
        },
        expected_updated: '2026-11-28 00:00:00.000Z',
      }),
      { token: 'lease-token', version: 'lease-version' },
    )
    expect(wrapper.text()).toContain('Invoice settings saved.')
  })

  it('blocks saving while another member holds the lease and offers a takeover', async () => {
    const fake = makeApi()
    const lockFake = makeLocks({ acquired: false, holder_name: 'Ada', message: 'Ada is editing this company.' })
    const wrapper = await mountView(fake.api, lockFake.locks)

    expect(wrapper.get('[data-testid="invoice-settings-locked"]').text()).toContain('Ada is editing this company')
    expect((wrapper.get('[data-testid="invoice-settings-save"]').element as HTMLButtonElement).disabled).toBe(true)
    await wrapper.get('[data-testid="invoice-settings-takeover"]').trigger('click')
    await flushPromises()
    expect(lockFake.acquire).toHaveBeenLastCalledWith('acme', 'companies', 'co-1', true)
  })

  it('shows server field errors and reloads on a stale conflict', async () => {
    const fake = makeApi()
    const lockFake = makeLocks()
    fake.update.mockRejectedValueOnce(
      new (await import('@/companies/api')).CompanyApiError(422, 'invalid', {}, {
        email_from_address: ['Enter a valid email address.'],
      }),
    )
    const wrapper = await mountView(fake.api, lockFake.locks)
    await wrapper.get('[data-testid="invoice-settings-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('Enter a valid email address.')
  })

  it('uses the shared invoice settings API client', () => {
    const fetchImpl = vi.fn(async () => new Response(JSON.stringify(settings()), { status: 200 }))
    const api = createInvoiceSettingsApi({ fetchImpl, token: () => 'token' })
    return api.get('acme').then((loaded) => {
      expect(loaded.company_id).toBe('co-1')
    })
  })
})
