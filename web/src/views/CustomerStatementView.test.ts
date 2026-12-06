// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import type { CompanyMembership } from '@/auth/types'
import type { InvoiceSettingsApi } from '@/companies/invoiceSettings'
import type { ContactRecord } from '@/contacts/api'
import type { EditLocksApi } from '@/editlock/api'
import type { StaffReportApi } from '@/reports/staff'
import CustomerStatementView from './CustomerStatementView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

function makeFake() {
  const statement = vi.fn(async () => ({
    key: 'reports.contact-statement',
    currency: 'USD',
    parameters: { start: '2025-01-01', end: '2026-01-01' },
    tables: [
      {
        key: 'statement',
        columns: [
          { key: 'date', label: 'Date', type: 'date' as const },
          { key: 'doc_no', label: 'Document', type: 'text' as const },
          { key: 'running', label: 'Running Balance', type: 'cents' as const },
        ],
        rows: [
          { values: { date: '2026-02-01', type: 'Invoice', doc_no: 'INV-1', running: 12500 } },
        ],
        totals: { opening: 7400, closing: 12500, current: 1500, b1_30: 11000, aging_total: 12500 },
      },
    ],
  }))
  return { statement } as unknown as StaffReportApi
}

const contact = {
  is_customer: true, display_name: 'Garden Studio', parent_name: 'Garden Group', email: 'customer@example.test',
  billing_line1: '12 Maple Avenue', billing_line2: 'Suite 4',
  billing_city: 'Portland', billing_region: 'OR', billing_postal_code: '97201',
} as ContactRecord

function signIn(membership: Partial<CompanyMembership> = {}) {
  rememberMe({
    id: 'staff', name: 'Tester', email: 'staff@example.test', locale: 'en', audience: 'staff',
    companies: [{ id: 'acme-record', slug: 'acme', name: 'Acme', role: 'owner',
      sections: ['customers', 'settings'], ...membership }],
  })
}

async function mountView(api: StaffReportApi, settings?: InvoiceSettingsApi, locks?: EditLocksApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:company/customers/:id/statement', name: 'customer-statement-page', component: CustomerStatementView }],
  })
  await router.push('/acme/customers/9/statement')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(CustomerStatementView, {
    props: { api, contacts: { getContact: vi.fn().mockResolvedValue(contact) },
      settings: settings ?? { forDocuments: vi.fn().mockResolvedValue({}), get: vi.fn(), update: vi.fn() }, locks },
    global: { plugins: [router, i18n], stubs: { AppShell: { template: '<main><slot /></main>' } } },
  })
  await flushPromises()
  await flushPromises()
  return wrapper
}

describe('CustomerStatementView', () => {
  it('loads the account activity statement and provides PDF paths to the authenticated document control', async () => {
    const fake = makeFake()
    const wrapper = await mountView(fake)
    expect(fake.statement).toHaveBeenCalledWith('acme', 9, expect.objectContaining({ type: 'open-invoices', range: 'all' }), expect.any(AbortSignal))
    const address = wrapper.get('[data-testid="statement-for"]')
    expect(address.findAll('p').map((line) => line.text())).toEqual([
      'Garden Group : Garden Studio', '12 Maple Avenue', 'Suite 4', 'Portland, OR, 97201',
    ])
    expect(wrapper.get('[data-testid="statement-as-of"]').text()).toBe('1/1/2026')
    await wrapper.get('[data-testid="statement-type"]').setValue('activity')
    await flushPromises()
    expect(fake.statement).toHaveBeenCalledWith('acme', 9, expect.objectContaining({ type: 'activity', range: 'this_fiscal_year_to_date' }), expect.any(AbortSignal))
    expect(wrapper.text()).toContain('INV-1')
    expect(wrapper.get('[data-testid="statement-period"]').text()).toBe('1/1/2025 – 1/1/2026')
    expect(wrapper.get('[data-testid="statement-total-due"]').text()).toBe('$125.00')
    expect(wrapper.get('[data-testid="statement-opening"]').text()).toBe('74.00')
    expect(wrapper.get('[data-testid="statement-aging"]').text()).toContain('110.00')
    expect(wrapper.text()).toContain('2/1/2026')
    expect(wrapper.text()).toContain('125.00')
    const [view, download] = wrapper.findAllComponents(DocumentPrintButton)
    expect(view!.props('company')).toBe('acme')
    expect(view!.props('path')).toContain('customers/9/statement/print?')
    expect(download!.props('path')).toContain('customers/9/statement/download?')
    expect(download!.props('download')).toBe(true)
  })

  it('saves only the selected statement type under the company lease', async () => {
    signIn()
    const defaults = { 'open-invoices': ['memo'], activity: ['type'] }
    const otherType = { ...defaults, activity: ['po'] }
    const forDocuments = vi.fn().mockResolvedValueOnce({ statement_columns: defaults })
      .mockResolvedValueOnce({ statement_columns: otherType })
    const saved = { 'open-invoices': ['terms'], activity: ['po'] }
    const settings: InvoiceSettingsApi = {
      get: vi.fn(),
      forDocuments,
      update: vi.fn().mockResolvedValue({ statement_columns: saved }),
    }
    const locks: EditLocksApi = {
      acquire: vi.fn().mockResolvedValue({ acquired: true, enabled: true, token: 'held-token', version: 'v2' }),
      heartbeat: vi.fn(), release: vi.fn().mockResolvedValue(undefined),
    }
    const wrapper = await mountView(makeFake(), settings, locks)
    const save = '[data-testid="statement-save-default-columns"]'
    expect(wrapper.find(save).exists()).toBe(false)
    await wrapper.get('[data-testid="statement-columns-button"]').trigger('click')
    await wrapper.get('[data-testid="statement-column-memo"]').setValue(false)
    await wrapper.get('[data-testid="statement-column-terms"]').setValue(true)
    await wrapper.get(save).trigger('click')
    await flushPromises()
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'companies', 'acme-record', false)
    expect(settings.get).not.toHaveBeenCalled()
    expect(settings.update).toHaveBeenCalledWith('acme', { statement_columns: saved }, { token: 'held-token', version: 'v2' })
    expect(locks.release).toHaveBeenCalledWith('held-token')
    expect(wrapper.find(save).exists()).toBe(false)
    await wrapper.get('[data-testid="statement-type"]').setValue('activity')
    await flushPromises()
    expect(wrapper.find('[data-testid="statement-column-header-po"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="statement-column-header-type"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    { role: 'custom' },
    { sections: ['customers'] },
    { disabled_sections: ['settings'] },
  ])('keeps the default action unavailable without company update and Settings access (%o)', async (member) => {
    signIn(member)
    const wrapper = await mountView(makeFake())
    await wrapper.get('[data-testid="statement-columns-button"]').trigger('click')
    await wrapper.get('[data-testid="statement-column-po"]').setValue(true)
    expect(wrapper.find('[data-testid="statement-save-default-columns"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="statement-column-header-po"]').exists()).toBe(true)
  })

  it('emails the statement through the staff endpoint', async () => {
    const fetch = vi.fn(async (_url: RequestInfo | URL, _request?: RequestInit) => new Response(JSON.stringify({ sent: true }), { status: 200 }))
    vi.stubGlobal('fetch', fetch)
    const wrapper = await mountView(makeFake())
    await wrapper.get('[data-testid="statement-columns-button"]').trigger('click')
    await wrapper.get('[data-testid="statement-column-memo"]').setValue(false)
    await wrapper.get('[data-testid="statement-column-po"]').setValue(true)
    await wrapper.get('[data-testid="statement-start"]').setValue('2025-06-01')
    await flushPromises()
    await wrapper.get('[data-testid="statement-columns-button"]').trigger('click')
    await wrapper.get('[data-testid="statement-email-open"]').trigger('click')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.find('[data-testid="statement-email"]').exists()).toBe(false)
    await wrapper.get('[data-testid="statement-email-open"]').trigger('click')
    const email = wrapper.get('[data-testid="statement-email"]')
    expect((email.get('input[type="email"]').element as HTMLInputElement).value).toBe('customer@example.test')
    await email.get('input[type="email"]').setValue('billing@example.test')
    await email.get('[data-testid="statement-cc-self"]').setValue(true)
    await email.trigger('submit')
    await flushPromises()
    expect(fetch).toHaveBeenCalledWith(
      '/api/lineledger/companies/acme/customers/9/statement/email',
      expect.objectContaining({ method: 'POST', body: expect.any(String) }),
    )
    const [, request] = vi.mocked(globalThis.fetch).mock.calls.find(([url]) => String(url).endsWith('/statement/email'))!
    expect(JSON.parse(String(request?.body))).toMatchObject({
      range: 'custom', type: 'open', start: '2025-06-01', end: '2026-01-01',
      cols: 'due_date,original,po', cc_self: true,
    })
    expect(wrapper.text()).toContain('Statement emailed.')
    vi.unstubAllGlobals()
  })

  it('changes the on-screen table when the column picker changes', async () => {
    const wrapper = await mountView(makeFake())
    const header = (key: string) => wrapper.find(`[data-testid="statement-column-header-${key}"]`)

    expect(header('memo').exists()).toBe(true)
    expect(header('po').exists()).toBe(false)

    await wrapper.get('[data-testid="statement-columns-button"]').trigger('click')
    const memo = wrapper.get('[data-testid="statement-column-memo"]')
    const outside = wrapper.get('[data-testid="statement-type"]').element
    await memo.trigger('focusout', { relatedTarget: outside })
    expect(wrapper.find('[data-testid="statement-column-memo"]').exists()).toBe(false)

    await wrapper.get('[data-testid="statement-columns-button"]').trigger('click')
    await wrapper.get('[data-testid="statement-column-memo"]').trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[data-testid="statement-column-memo"]').exists()).toBe(false)

    await wrapper.get('[data-testid="statement-columns-button"]').trigger('click')
    await wrapper.get('[data-testid="statement-column-memo"]').setValue(false)
    await wrapper.get('[data-testid="statement-column-po"]').setValue(true)
    await flushPromises()

    expect(header('memo').exists()).toBe(false)
    expect(header('po').exists()).toBe(true)
    expect(header('po').text()).toBe('P.O. #')
    const print = wrapper.getComponent(DocumentPrintButton)
    expect(print.props('path')).toContain('cols=')
    expect(print.props('path')).toContain('po')
    expect(print.props('path')).not.toContain('memo')
  })
})
