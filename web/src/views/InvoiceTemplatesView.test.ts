// @vitest-environment happy-dom
import { selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { DocumentsApi, SalesDocumentOptions } from '@/documents/api'
import type { EditLocksApi } from '@/editlock/api'
import type { InvoiceTemplateRow, SalesTemplatesApi } from '@/documents/salesTemplatesApi'
import { en } from '@/i18n/en'
import InvoiceTemplatesView from './InvoiceTemplatesView.vue'

afterEach(() => vi.clearAllMocks())

function template(overrides: Partial<InvoiceTemplateRow> = {}): InvoiceTemplateRow {
  return {
    id: 4,
    record_id: 'template-rec-4',
    name: 'Standard package',
    is_active: true,
    updated: '2026-06-01 00:00:00.000Z',
    lines: [
      {
        id: 41, account_id: 3, description: 'Consulting', quantity: '10.0000', unit_price_cents: 10000,
        tax_code_id: 8, line_order: 0,
      },
    ],
    ...overrides,
  }
}

function options(): SalesDocumentOptions {
  return {
    today: '2026-06-01',
    company_currency_code: 'USD',
    customers: [],
    accounts: [{ id: 3, code: '4000', name: 'Revenue', type: 'income', subtype: 'income', active: true }],
    items: [{ id: 5, name: 'Consulting', description: 'Advisory', sku: 'C1', active: true, track_inventory: false, income_account_id: 3, default_price_cents: 10000, default_tax_code_id: 8 }],
    tax_codes: [{ id: 8, code: 'TAX', rate: '5', is_active: true, applies_to: 'both' }],
    terms: [],
    sales_reps: [],
    payment_methods: [],
    deposit_accounts: [],
    classes: [],
    locations: [],
    funds: [],
  }
}

function fakeLocks(acquired = true) {
  return {
    acquire: vi.fn(async () => acquired
      ? { acquired: true, enabled: true, token: 'lease-token', version: '2', noun: 'invoice template' }
      : { acquired: false, enabled: true, noun: 'invoice template', message: 'This template is being edited by someone else.' }),
    heartbeat: vi.fn(async () => ({ status: 'held', version: '2' })),
    release: vi.fn(async () => undefined),
  }
}

async function mountView(api: SalesTemplatesApi, path: string, locks?: EditLocksApi) {
  const documents = { getSalesDocumentOptions: vi.fn(async () => options()) } as unknown as DocumentsApi
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/invoice-templates', name: 'invoice-templates', component: InvoiceTemplatesView },
      { path: '/:company/invoice-templates/create', name: 'invoice-templates-create', component: InvoiceTemplatesView },
      { path: '/:company/invoice-templates/:id/edit', name: 'invoice-templates-edit', component: InvoiceTemplatesView },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InvoiceTemplatesView, {
    props: { api, documents, ...(locks ? { locks } : {}) },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('InvoiceTemplatesView', () => {
  it('lists templates and deletes one under the lease', async () => {
    const listInvoiceTemplates = vi.fn(async () => ({ items: [template()] }))
    const deleteInvoiceTemplate = vi.fn(async () => undefined)
    const api = { listInvoiceTemplates, deleteInvoiceTemplate } as unknown as SalesTemplatesApi
    const locks = fakeLocks()
    const { wrapper } = await mountView(api, '/acme/invoice-templates', locks as unknown as EditLocksApi)

    expect(wrapper.get('[data-testid="invoice-template-row-4"]').text()).toContain('Standard package')
    await wrapper.get('[data-testid="delete-invoice-template-4"]').trigger('click')
    await wrapper.get('[data-testid="delete-invoice-template-4"]').trigger('click')
    await flushPromises()

    expect(locks.acquire).toHaveBeenCalledWith('acme', 'invoice_templates', 'template-rec-4', false)
    expect(deleteInvoiceTemplate).toHaveBeenCalledWith('acme', 4, { token: 'lease-token', version: '2' })
  })

  it('creates a template from the form and returns to the list', async () => {
    const listInvoiceTemplates = vi.fn(async () => ({ items: [] as InvoiceTemplateRow[] }))
    const createInvoiceTemplate = vi.fn(async () => template())
    const api = { listInvoiceTemplates, createInvoiceTemplate } as unknown as SalesTemplatesApi
    const { wrapper, router } = await mountView(api, '/acme/invoice-templates/create')

    await wrapper.get('[data-testid="invoice-template-name"]').setValue('Retainer')
    await selectCombo(wrapper.get('[data-testid="invoice-template-form"] [role="combobox"]'), '5')
    expect((wrapper.get('[data-testid="invoice-template-description"]').element as HTMLInputElement).value).toBe('Advisory')
    expect((wrapper.get('[data-testid="invoice-template-price"]').element as HTMLInputElement).value).toBe('100.00')
    expect(wrapper.get('[data-testid="invoice-template-total"]').text()).toBe('105.00')
    await wrapper.get('[data-testid="invoice-template-description"]').setValue('Monthly retainer')
    await wrapper.get('[data-testid="invoice-template-quantity"]').setValue('1')
    await wrapper.get('[data-testid="invoice-template-price"]').setValue('500.00')
    await wrapper.get('[data-testid="invoice-template-form"]').trigger('submit')
    await flushPromises()

    expect(createInvoiceTemplate).toHaveBeenCalledWith('acme', expect.objectContaining({
      name: 'Retainer', is_active: true,
      lines: [expect.objectContaining({ account_id: 3, item_id: 5, tax_code_id: 8, description: 'Monthly retainer', quantity: '1', unit_price_cents: 50000 })],
    }))
    expect(router.currentRoute.value.name).toBe('invoice-templates')
  })

  it('reopens a template with zero quantity and saves with the lease', async () => {
    const listInvoiceTemplates = vi.fn(async () => ({ items: [] as InvoiceTemplateRow[] }))
    const getInvoiceTemplate = vi.fn(async () => template({
      lines: [{ id: 42, description: 'Placeholder', quantity: '0.0000', unit_price_cents: 10000, line_order: 0 }],
    }))
    const updateInvoiceTemplate = vi.fn(async () => template())
    const api = { listInvoiceTemplates, getInvoiceTemplate, updateInvoiceTemplate } as unknown as SalesTemplatesApi
    const locks = fakeLocks()
    const { wrapper } = await mountView(api, '/acme/invoice-templates/4/edit', locks as unknown as EditLocksApi)

    expect(locks.acquire).toHaveBeenCalledWith('acme', 'invoice_templates', 'template-rec-4', false)
    expect((wrapper.get('[data-testid="invoice-template-quantity"]').element as HTMLInputElement).value).toBe('0')
    await wrapper.get('[data-testid="invoice-template-form"]').trigger('submit')
    await flushPromises()

    expect(updateInvoiceTemplate).toHaveBeenCalledWith('acme', 4, expect.objectContaining({
      lines: [expect.objectContaining({ quantity: '0', unit_price_cents: 10000 })],
    }), { token: 'lease-token', version: '2' })
  })
})
