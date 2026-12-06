// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AttachmentsApi } from '@/attachments/api'
import type { InboxApi, InboxDetail } from '@/documents/inboxApi'
import { en } from '@/i18n/en'
import InboxItemView from './InboxItemView.vue'

function detail(overrides: Partial<InboxDetail> = {}): InboxDetail {
  return {
    item: {
      id: 12,
      source: 'upload',
      status: 'needs_review',
      original_filename: 'receipt.pdf',
      mime: 'application/pdf',
      extracted: { vendor: 'Acme Supplies', amount_cents: 10500, currency: 'USD', date: '2026-06-15' },
      suggested_contact_id: 500,
      suggested_document_type: 'bill',
      created: '2026-06-01 00:00:00.000Z',
      updated: '2026-06-01 00:00:00.000Z',
    },
    company_ocr_enabled: true,
    operator_ocr_enabled: true,
    ocr_available: true,
    options: {
      contacts: [
        { id: 500, display_name: 'Acme Supplies', is_customer: false, is_vendor: true, is_employee: false },
        { id: 501, display_name: 'Erin Employee', is_customer: false, is_vendor: false, is_employee: true },
      ],
      accounts: [
        { id: 6000, code: '6000', name: 'Office Supplies', type: 'expense', subtype: 'expense', active: true, use_for_expenses: false },
        { id: 1000, code: '1000', name: 'Operating Chequing', type: 'asset', subtype: 'bank', active: true, use_for_expenses: false },
      ],
      payment_accounts: [
        { id: 1000, code: '1000', name: 'Operating Chequing', type: 'asset', subtype: 'bank', active: true, use_for_expenses: false },
      ],
      tax_codes: [{ id: 301, code: 'SALES', name: 'Sales tax', rate: '5', rate_bp: 500 }],
      bank_lines: [
        { id: 901, account_id: 1000, account_code: '1000', account_name: 'Operating Chequing', txn_date: '2026-06-12', amount_cents: -10500, description: 'ACME' },
      ],
    },
    defaults: {
      document_type: 'bill',
      vendor: 'Acme Supplies',
      date: '2026-06-15',
      contact_id: 500,
      lines: [
        {
          account_id: 6000,
          description: 'Acme Supplies',
          amount_cents: 10000,
          tax_code_id: 301,
          secondary_tax_code_id: null,
          tax_override_cents: 500,
          secondary_tax_override_cents: null,
        },
      ],
      category_reason: 'You usually file Acme Supplies here.',
    },
    ...overrides,
  }
}

function makeFake() {
  const get = vi.fn(async () => detail())
  const promote = vi.fn(async () => ({ document_type: 'bill', document_id: 77 }))
  const api = { list: vi.fn(), upload: vi.fn(), get, dismiss: vi.fn(), promote } as unknown as InboxApi
  const attachments = {
    list: vi.fn(),
    upload: vi.fn(),
    remove: vi.fn(),
    download: vi.fn(),
  } as unknown as AttachmentsApi
  return { api, attachments, get, promote }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/inbox', name: 'inbox', component: { template: '<div />' } },
      { path: '/:company/inbox/:id', name: 'inbox-item', component: InboxItemView },
      { path: '/:company/purchases/bills/:id', name: 'purchases-bills-show', component: { template: '<div />' } },
      { path: '/:company/expenses/:id', name: 'expenses-show', component: { template: '<div />' } },
      { path: '/:company/reimbursements/:id', name: 'reimbursements-show', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/inbox/12')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InboxItemView, {
    props: { api: fake.api, attachments: fake.attachments },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('InboxItemView', () => {
  it('pre-fills the review form from the OCR extraction and tax mapping', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.get).toHaveBeenCalledWith('acme', 12)
    expect((wrapper.get('[data-testid="inbox-vendor"]').element as HTMLInputElement).value).toBe('Acme Supplies')
    expect((wrapper.get('[data-testid="inbox-date"]').element as HTMLInputElement).value).toBe('2026-06-15')
    expect((wrapper.get('[data-testid="inbox-line-amount"]').element as HTMLInputElement).value).toBe('100.00')
    expect(wrapper.get('[data-testid="inbox-line-total"]').text()).toBe('105.00')
    expect(wrapper.get('[data-testid="inbox-total"]').text()).toBe('105.00')
    expect(wrapper.text()).toContain('You usually file Acme Supplies here.')
  })

  it('promotes the bill with the reviewed lines and navigates to it', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake)

    await wrapper.get('[data-testid="inbox-create-draft"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.promote).toHaveBeenCalledWith('acme', 12, {
      document_type: 'bill',
      vendor: 'Acme Supplies',
      date: '2026-06-15',
      contact_id: 500,
      payment_account_id: null,
      bank_line_id: null,
      lines: [
        {
          account_id: 6000,
          description: 'Acme Supplies',
          amount_cents: 10000,
          tax_code_id: 301,
          secondary_tax_code_id: null,
          tax_override_cents: 500,
          secondary_tax_override_cents: null,
        },
      ],
    })
    expect(router.currentRoute.value.name).toBe('purchases-bills-show')
    expect(router.currentRoute.value.params.id).toBe('77')
  })

  it('requires a payment account when filing as an expense', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="inbox-document-type"]').setValue('expense')
    await wrapper.get('[data-testid="inbox-create-draft"]').trigger('click')
    await flushPromises()

    expect(fake.promote).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('Choose the account the expense was paid from.')
  })

  it('promotes an expense with the chosen payment account', async () => {
    const fake = makeFake()
    fake.promote.mockResolvedValueOnce({ document_type: 'expense', document_id: 88 })
    const { wrapper, router } = await mountView(fake)

    await wrapper.get('[data-testid="inbox-document-type"]').setValue('expense')
    await wrapper.get('[data-testid="inbox-payment-account"]').setValue('1000')
    await wrapper.get('[data-testid="inbox-create-draft"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.promote).toHaveBeenCalledWith('acme', 12, expect.objectContaining({
      document_type: 'expense',
      contact_id: 500,
      payment_account_id: 1000,
    }))
    expect(router.currentRoute.value.name).toBe('expenses-show')
  })
})
