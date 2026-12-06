// @vitest-environment happy-dom
import { comboLabels, comboValue, selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import type { ContactRecord, ContactsApi, ContactListResponse } from '@/contacts/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import type { InventoryApi, ItemResult } from '@/inventory/api'
import type { PaymentTermRow, ReferenceListsApi, TaxCodeRow } from '@/reference/api'
import {
  RecurringApiError,
  type RecurringApi,
  type RecurringDocument,
} from '@/recurring/api'
import RecurringDocumentsView from './RecurringDocumentsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function fakeLocks(): EditLocksApi {
  return {
    acquire: vi.fn(async () => ({
      acquired: true,
      token: 't'.repeat(40),
      version: 'v'.repeat(20),
      noun: 'recurring document schedule',
    })),
    heartbeat: vi.fn(async () => ({ status: 'held' })),
    release: vi.fn(async () => undefined),
  }
}

function document(overrides: Partial<RecurringDocument> = {}): RecurringDocument {
  return {
    id: 'rd-1',
    record_id: 'rec-rd-1',
    document_type: 'invoice',
    name: 'Monthly retainer',
    memo: '',
    contact_id: 11,
    vendor_reference: '',
    terms_id: 0,
    automation_mode: 'draft',
    frequency: 'monthly',
    day_anchor: 'last_day',
    day_of_month: 0,
    start_date: '2026-01-01',
    end_type: 'never',
    end_date: '',
    max_occurrences: 0,
    is_active: true,
    lines: [
      { account_id: 1, description: 'Services', quantity: '1', unit_price_cents: 5000 },
    ],
    next_run_date: '2026-12-31',
    occurrences_generated: 2,
    last_generated_at: '2026-11-30',
    paused_reason: '',
    updated: '2026-11-01 00:00:00.000Z',
    ...overrides,
  }
}

function account(id: number, code: string, name: string, type = 'income'): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype: type === 'income' ? 'income' : 'expense',
    normal_balance: type === 'income' ? 'credit' : 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01',
  }
}

function contact(id: number, name: string, customer: boolean): ContactRecord {
  return {
    id,
    display_name: name,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: customer,
    is_vendor: !customer,
    is_employee: false,
    billing_line1: '',
    billing_line2: '',
    billing_city: '',
    billing_province: '',
    billing_postal_code: '',
    billing_country: '',
    shipping_line1: '',
    shipping_line2: '',
    shipping_city: '',
    shipping_province: '',
    shipping_postal_code: '',
    shipping_country: '',
    notes: '',
    currency_code: 'CAD',
    payment_terms_id: 0,
    default_tax_code_id: 0,
    active: true,
    updated: '2026-01-01',
  } as unknown as ContactRecord
}

const customer = contact(11, 'Ada Customer', true)
const vendor = contact(12, 'Vendor Supply', false)

const item = {
  id: 5,
  item_category_id: 0,
  sku: 'CONSULT',
  name: 'Consulting',
  description: 'Consulting services',
  type: 'service',
  track_inventory: false,
  income_account_id: 1,
  expense_account_id: 2,
  inventory_asset_account_id: 0,
  cogs_account_id: 0,
  default_price_cents: 15000,
  reorder_point: '0',
  qty_on_hand: '0',
  avg_cost_cents: 0,
  active: true,
  default_tax_code_id: 0,
  default_secondary_tax_code_id: 0,
  created: '2026-01-01',
  updated: '2026-01-01',
} as ItemResult

const taxCode: TaxCodeRow = {
  id: 3,
  record_id: 'tax-3',
  code: 'GST',
  name: 'GST 5%',
  rate: '5.0000',
  agency_id: 1,
  applies_to: 'both',
  is_recoverable: true,
  is_active: true,
}

const term: PaymentTermRow = {
  id: 4,
  record_id: 'term-4',
  name: 'Net 30',
  days: 30,
  is_active: true,
}

function makeFake(invoice = document(), bill = document({ id: 'rd-2', document_type: 'bill', name: 'Rent bill', contact_id: 12 })) {
  const listDocuments = vi.fn(async (_slug: string, kind: string) => ({
    items: kind === 'invoice' ? [invoice] : [bill],
  }))
  const listAllDocuments = vi.fn(async (_slug: string, filter: { type?: string } = {}) => {
    const items = filter.type === 'bill' ? [bill] : filter.type === 'invoice' ? [invoice] : [invoice, bill]
    return { items, meta: { page: 1, per_page: 25, total: items.length, total_pages: 1 } }
  })
  const getDocument = vi.fn(async (_slug: string, kind: string, id: string) => {
    const record = id === bill.id ? bill : invoice
    if (record.document_type !== kind) {
      throw new RecurringApiError(404, 'The requested recurring document wasn’t found.')
    }
    return record
  })
  const createDocument = vi.fn(
    async (_slug: string, kind: string, input: Partial<RecurringDocument>) => ({
      ...invoice,
      ...input,
      id: 'rd-new',
      document_type: kind,
    }),
  )
  const updateDocument = vi.fn(
    async (_slug: string, _kind: string, _id: string, input: Partial<RecurringDocument>) => ({
      ...invoice,
      ...input,
      updated: '2026-12-02 00:00:00.000Z',
    }),
  )
  const removeDocument = vi.fn(async () => undefined)
  const pauseDocument = vi.fn(
    async (_slug: string, kind: string, id: string, _lease?: unknown) => ({
      ...(id === bill.id ? bill : invoice),
      document_type: kind,
      is_active: false,
    }),
  )
  const resumeDocument = vi.fn(
    async (_slug: string, kind: string, id: string, _lease?: unknown) => ({
      ...(id === bill.id ? bill : invoice),
      document_type: kind,
      is_active: true,
      paused_reason: '',
    }),
  )
  const generatedDocuments = [
    {
      id: 41,
      document_no: 'INV-000041',
      document_date: '2026-11-30',
      total_cents: 5000,
      status: 'draft',
    },
  ]
  const listGeneratedDocuments = vi.fn(async () => ({ items: generatedDocuments }))
  const generateDocument = vi.fn(async () => ({
    generated: { id: 42, document_type: 'invoice', period: '2026-12-31', posted: false },
    schedule: { ...invoice, occurrences_generated: invoice.occurrences_generated + 1 },
  }))
  const api = {
    listDocuments,
    listAllDocuments,
    getDocument,
    createDocument,
    updateDocument,
    removeDocument,
    pauseDocument,
    resumeDocument,
    listGeneratedDocuments,
    generateDocument,
  } as unknown as RecurringApi
  return {
    api,
    invoice,
    bill,
    listDocuments,
    listAllDocuments,
    getDocument,
    createDocument,
    updateDocument,
    removeDocument,
    pauseDocument,
    resumeDocument,
    listGeneratedDocuments,
    generateDocument,
    generatedDocuments,
  }
}

async function mountAt(path: string, fake: ReturnType<typeof makeFake>, inventory = true) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/recurring', name: 'recurring', component: RecurringDocumentsView },
      { path: '/:company/recurring/create', name: 'recurring-create', component: RecurringDocumentsView },
      {
        path: '/:company/recurring/:id/edit',
        name: 'recurring-edit',
        component: RecurringDocumentsView,
      },
      { path: '/:company/recurring/:id', name: 'recurring-show', component: RecurringDocumentsView },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(RecurringDocumentsView, {
    props: {
      api: fake.api,
      locks: fakeLocks(),
      accountsApi: {
        listAllAccounts: async () => [
          account(1, '4000', 'Sales'),
          account(2, '5000', 'Expenses', 'expense'),
        ],
      },
      contactsApi: {
        listContacts: async (_slug: string, opts?: { role?: string }): Promise<ContactListResponse> => ({
          items: opts?.role === 'vendor' ? [vendor] : [customer],
          next_after: null,
        }),
      } as unknown as Pick<ContactsApi, 'listContacts'>,
      inventoryApi: inventory ? {
        listAllItems: async () => [item],
      } as unknown as Pick<InventoryApi, 'listAllItems'> : undefined,
      referenceApi: {
        get: async (_slug: string, kind: string) =>
          kind === 'items' ? { kind, items: [{ ...item, name: 'Picker item' }] } : kind === 'tax-codes'
            ? { kind, items: [taxCode] }
            : { kind, items: [term] },
      } as unknown as Pick<ReferenceListsApi, 'get'>,
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('RecurringDocumentsView', () => {
  it('lists invoice and bill schedules with contact, type and schedule columns', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring', fake)

    expect(fake.listAllDocuments).toHaveBeenCalledWith('acme', { type: 'all', page: 1 })
    const rows = wrapper.findAll('[data-testid="recurring-document-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Monthly retainer')
    expect(rows[0].text()).toContain('Invoice')
    expect(rows[0].text()).toContain('Ada Customer')
    expect(rows[0].text()).toContain('2026-12-31')
    expect(rows[1].text()).toContain('Rent bill')
    expect(rows[1].text()).toContain('Vendor Supply')
  })

  it.each(['invoice', 'bill'] as const)('applies a %s contact default to blank lines only', async (kind) => {
    const fake = makeFake()
    const role = kind === 'bill' ? { is_customer: false, is_vendor: true } : { is_customer: true, is_vendor: false }
    fake.api.documentOptions = vi.fn(async () => ({
      kind,
      contacts: [
        { id: 21, display_name: 'With defaults', ...role, default_terms_id: 4, default_tax_code_id: 3 },
        { id: 22, display_name: 'Opposite-side tax', ...role, default_tax_code_id: 5 },
      ],
      accounts: [],
      items: [],
      tax_codes: [
        taxCode,
        { ...taxCode, id: 5, applies_to: kind === 'bill' ? 'sale_only' : 'purchase_only' },
        { ...taxCode, id: 6, applies_to: 'both', code: 'OTHER' },
      ],
      payment_terms: [term],
      classifications: [],
      locations: [],
      funds: [],
    }))
    const { wrapper } = await mountAt(`/acme/recurring/create?type=${kind}`, fake)
    await wrapper.get('[data-testid="recurring-document-add-line"]').trigger('click')
    const first = wrapper.get<HTMLSelectElement>('[data-testid="recurring-line-tax-0"]')
    const second = wrapper.get<HTMLSelectElement>('[data-testid="recurring-line-tax-1"]')
    const terms = wrapper.get<HTMLSelectElement>('[data-testid="recurring-terms"]')
    const contact = wrapper.get('[data-testid="recurring-contact"]')
    await selectCombo(first, '6')
    await selectCombo(contact, '22')
    expect(comboValue(second)).toBe('0')
    await selectCombo(contact, '21')
    expect(comboValue(first)).toBe('6')
    expect(comboValue(second)).toBe('3')
    expect(terms.element.value).toBe('4')
  })

  it('creates a recurring invoice from the form', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring/create?type=invoice', fake)

    await selectCombo(wrapper.get('[data-testid="recurring-contact"]'), '11')
    await wrapper.get('[data-testid="recurring-name"]').setValue('Monthly retainer')
    await selectCombo(wrapper.get('[data-testid="recurring-line-item-0"]'), '5')
    await flushPromises()
    await wrapper.get('[data-testid="recurring-line-quantity-0"]').setValue('2')
    await wrapper.get('[data-testid="recurring-line-price-0"]').setValue('150.00')
    await wrapper.get('[data-testid="recurring-document-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createDocument).toHaveBeenCalledWith(
      'acme',
      'invoice',
      expect.objectContaining({
        contact_id: 11,
        name: 'Monthly retainer',
        automation_mode: 'draft',
        lines: [
          expect.objectContaining({
            account_id: 1,
            description: 'Consulting services',
            quantity: '2',
            unit_price_cents: 15000,
          }),
        ],
      }),
    )
  })

  it('creates a recurring bill with the vendor and bill fields', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring/create?type=bill', fake)

    await selectCombo(wrapper.get('[data-testid="recurring-contact"]'), '12')
    await wrapper.get('[data-testid="recurring-vendor-reference"]').setValue('INV-77')
    await selectCombo(wrapper.get('[data-testid="recurring-line-account-0"]'), '2')
    await wrapper.get('[data-testid="recurring-line-quantity-0"]').setValue('1')
    await wrapper.get('[data-testid="recurring-line-price-0"]').setValue('75.00')
    await wrapper.get('[data-testid="recurring-document-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createDocument).toHaveBeenCalledWith(
      'acme',
      'bill',
      expect.objectContaining({
        contact_id: 12,
        vendor_reference: 'INV-77',
        bill_type: 'vendor',
        automation_mode: 'draft',
      }),
    )
  })

  it('loads an existing schedule for edit and saves with expected_updated', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring/rd-1/edit', fake)

    expect(fake.getDocument).toHaveBeenCalledWith('acme', 'invoice', 'rd-1')
    expect(wrapper.get<HTMLInputElement>('[data-testid="recurring-name"]').element.value).toBe(
      'Monthly retainer',
    )

    await wrapper.get('[data-testid="recurring-document-form"]').trigger('submit')
    await flushPromises()

    expect(fake.updateDocument).toHaveBeenCalledWith(
      'acme',
      'invoice',
      'rd-1',
      expect.objectContaining({
        contact_id: 11,
        expected_updated: '2026-11-01 00:00:00.000Z',
      }),
      expect.objectContaining({ token: 't'.repeat(40), version: 'v'.repeat(20) }),
    )
  })

  it('pauses and resumes a schedule from the show screen without resubmitting the template', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring/rd-1', fake)

    await wrapper.get('[data-testid="recurring-actions-menu"]').trigger('click')
    await wrapper.get('[data-testid="recurring-document-pause"]').trigger('click')
    await flushPromises()
    expect(fake.pauseDocument).toHaveBeenCalledWith(
      'acme',
      'invoice',
      'rd-1',
      expect.objectContaining({ token: 't'.repeat(40) }),
    )
    expect(fake.updateDocument).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="recurring-actions-menu"]').trigger('click')
    await wrapper.get('[data-testid="recurring-document-resume"]').trigger('click')
    await flushPromises()
    expect(fake.resumeDocument).toHaveBeenCalledWith(
      'acme',
      'invoice',
      'rd-1',
      expect.objectContaining({ token: 't'.repeat(40) }),
    )
  })

  it('lists generated documents and generates one now', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring/rd-1', fake)

    expect(fake.listGeneratedDocuments).toHaveBeenCalledWith('acme', 'invoice', 'rd-1')
    expect(wrapper.get('[data-testid="recurring-document-generated"]').text()).toContain(
      'INV-000041',
    )

    await wrapper.get('[data-testid="recurring-document-generate"]').trigger('click')
    await flushPromises()
    expect(fake.generateDocument).toHaveBeenCalledWith(
      'acme',
      'invoice',
      'rd-1',
      expect.objectContaining({ token: 't'.repeat(40) }),
    )
  })

  it('shows the contact validation message before calling the API', async () => {
    const fake = makeFake()
    const { wrapper } = await mountAt('/acme/recurring/create?type=invoice', fake)

    await wrapper.get('[data-testid="recurring-document-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('Select a customer.')
    expect(fake.createDocument).not.toHaveBeenCalled()
  })

  it('shows the server validation message when the API refuses a save', async () => {
    const fake = makeFake()
    fake.createDocument.mockRejectedValueOnce(
      new RecurringApiError(422, 'Select an active contact with the document’s role.'),
    )
    const { wrapper } = await mountAt('/acme/recurring/create?type=invoice', fake)

    await selectCombo(wrapper.get('[data-testid="recurring-contact"]'), '11')
    await selectCombo(wrapper.get('[data-testid="recurring-line-account-0"]'), '1')
    await wrapper.get('[data-testid="recurring-document-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain(
      'Select an active contact with the document’s role.',
    )
  })
  it('loads items from the Customers and Vendors picker', async () => {
    const { wrapper } = await mountAt('/acme/recurring/create', makeFake(), false)
    await flushPromises()
    expect(await comboLabels(wrapper.get('[data-testid="recurring-line-item-0"]'))).toContain('CONSULT — Picker item')
  })
})
