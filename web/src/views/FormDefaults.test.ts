// @vitest-environment happy-dom
import { comboLabels, selectCombo } from '@/components/ui/comboTestSupport'
import { chooseCombo } from '@/components/ui/comboTestUtils'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Component } from 'vue'
import { en } from '@/i18n/en'
import BillsView from './BillsView.vue'
import ChequesView from './ChequesView.vue'
import CreditMemosView from './CreditMemosView.vue'
import EstimatesView from './EstimatesView.vue'
import InvoicesView from './InvoicesView.vue'
import PurchaseOrdersView from './PurchaseOrdersView.vue'
import RecurringDocumentsView from './RecurringDocumentsView.vue'
import SalesOrdersView from './SalesOrdersView.vue'
import SalesReceiptsView from './SalesReceiptsView.vue'
import VendorCreditsView from './VendorCreditsView.vue'

afterEach(() => vi.unstubAllGlobals())

// Every form gets every code, so only the form's own rule keeps the wrong one out.
const SALE = 41
const BUY = 42
const BOTH = 43

function choices(side: number) {
  const wrong = side === SALE ? BUY : SALE
  const code = (id: number, applies_to: string) => ({ id, name: `T${id}`, code: `T${id}`, rate: '5.00000', applies_to, is_active: true, is_recoverable: true })
  const contact = (id: number, default_tax_code_id: number, default_terms_id: number) => ({
    id, display_name: `Contact ${id}`, is_customer: true, is_vendor: true, active: true, default_tax_code_id, default_terms_id,
  })
  const item = (id: number, first: number, second: number) => ({
    id, name: `Item ${id}`, sku: '', description: `About ${id}`, active: true, is_active: true, track_inventory: false,
    income_account_id: 18, expense_account_id: 18, default_price_cents: 100 * id, default_tax_code_id: first, default_secondary_tax_code_id: second,
  })
  const account = (id: number, default_tax_code_id: number) => ({
    id, code: String(id), name: `Account ${id}`, type: side === SALE ? 'income' : 'expense', subtype: side === SALE ? 'income' : 'expense',
    active: true, is_active: true, default_tax_code_id,
  })
  const terms = [{ id: 23, name: 'Net 14', days: 14, is_active: true }, { id: 24, name: 'Net 45', days: 45, is_active: true }]
  const lists: Record<string, unknown[]> = {
    accounts: [account(17, wrong), account(18, 0), account(19, BOTH)],
    contacts: [contact(20, BOTH, 23), contact(21, wrong, 24), contact(22, 0, 0)],
    items: [item(30, wrong, BOTH), item(34, 0, 0), item(35, BOTH, side), { ...item(36, 0, 0), type: 'bundle' }],
    'tax-codes': [code(SALE, 'sale_only'), code(BUY, 'purchase_only'), code(BOTH, 'both')],
    'payment-terms': terms, classifications: [], locations: [], funds: [],
  }
  const options = {
    today: '2026-05-04', company_currency_code: 'USD', payment_accounts: [], payment_methods: [], deposit_accounts: [], sales_reps: [],
    classes: [], locations: [], funds: [], classifications: [], bundle_components: [{ bundle_id: 36, item_id: 30, quantity: '2' }],
    accounts: lists.accounts, items: lists.items, customers: lists.contacts, contacts: lists.contacts,
    tax_codes: lists['tax-codes'], terms, payment_terms: terms,
  }
  return { lists, options, wrong }
}

async function open(component: Component, path: string, name: string, side: number, refuse = '') {
  const { lists, options, wrong } = choices(side)
  const writes: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
    const url = new URL(String(input), 'http://test.local')
    if ((init?.method ?? 'GET') !== 'GET') writes.push(url.pathname)
    if (refuse && (url.pathname + url.search).endsWith(refuse)) return Response.json({ message: 'Denied by section' }, { status: 403 })
    const kind = url.searchParams.get('picker') ?? url.pathname.split('/').pop()!
    const body = url.pathname.includes('/form-options/') || url.searchParams.has('picker') ? { kind, items: lists[kind] ?? [] }
      : kind === 'options' ? options : { items: [], features: {} }
    return Response.json(body)
  }))
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: `/:company${path.split('?')[0]}`, component, name },
    { path: '/:rest(.*)*', component: { template: '<div />' }, name: 'staff-home' },
  ] })
  await router.push(`/acme${path}`)
  const wrapper = mount(component, { global: {
    plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
    stubs: { AppShell: { template: '<main><slot /></main>' }, RouterLink: { template: '<a><slot /></a>' }, AttachmentsPanel: true, DocumentPrintButton: true },
  } })
  for (let i = 0; i < 4; i++) await flushPromises()
  const field = (id: string) => wrapper.get<HTMLInputElement | HTMLSelectElement>(`[data-testid="${id}"]`)
  const value = (id: string) => {
    const control = field(id)
    if (control.attributes('role') !== 'combobox') return Number(control.element.value) || 0
    return Number(control.attributes('data-value') ?? control.attributes('data-selected-id')) || 0
  }
  const set = async (id: string, next: number) => {
    const select = field(id)
    if (select.attributes('role') !== 'combobox') await select.setValue(next ? String(next) : select.findAll('option')[0]!.element.getAttribute('value') ?? '')
    else if (select.element.closest('[data-ui-combo]')) await selectCombo(select, next ? String(next) : '')
    else if (next) await chooseCombo(select, next)
    else await new DOMWrapper(select.element.parentElement!).get('button[aria-label="Clear selection"]').trigger('click')
    await flushPromises()
  }
  return { wrapper, value, set, wrong, writes }
}

type Form = { component: Component; path: string; name: string; side: number; contact: string; terms?: string; item: string; account?: string; tax: string; second: string; keepsPriced?: boolean }
const line = (prefix: string) => ({ item: `${prefix}-line-item`, account: `${prefix}-line-account`, tax: `${prefix}-line-tax`, second: `${prefix}-line-secondary-tax` })
const recurring = { item: 'recurring-line-item-0', account: 'recurring-line-account-0', tax: 'recurring-line-tax-0', second: 'recurring-line-secondary-tax-0', contact: 'recurring-contact', terms: 'recurring-terms', name: 'recurring-create' }
const forms: [string, Form][] = [
  ['estimates', { component: EstimatesView, path: '/estimates/create', name: 'estimates-create', side: SALE, contact: 'estimate-customer', terms: 'estimate-terms', ...line('estimate') }],
  ['sales orders', { component: SalesOrdersView, path: '/sales-orders/create', name: 'sales-orders-create', side: SALE, contact: 'sales-order-customer', terms: 'sales-order-terms', ...line('sales-order') }],
  ['invoices', { component: InvoicesView, path: '/invoices/create', name: 'sales-invoices-create', side: SALE, contact: 'invoice-customer', terms: 'invoice-terms', ...line('invoice'), tax: 'invoice-line-tax-code', keepsPriced: true }],
  ['credit memos', { component: CreditMemosView, path: '/credit-memos/create', name: 'credit-memos-create', side: SALE, contact: 'credit-memo-customer', ...line('credit-memo'), tax: 'credit-memo-line-tax-code' }],
  ['sales receipts', { component: SalesReceiptsView, path: '/sales-receipts/create', name: 'sales-receipts-create', side: SALE, contact: 'sales-receipt-customer', ...line('sales-receipt'), account: undefined }],
  ['bills', { component: BillsView, path: '/bills/create', name: 'purchases-bills-create', side: BUY, contact: 'bill-vendor', terms: 'bill-terms', ...line('bill'), tax: 'bill-line-tax-code', second: 'bill-line-secondary-tax-code' }],
  ['purchase orders', { component: PurchaseOrdersView, path: '/purchase-orders/create', name: 'purchase-orders-create', side: BUY, contact: 'purchase-order-vendor', terms: 'purchase-order-terms', ...line('purchase-order') }],
  ['vendor credits', { component: VendorCreditsView, path: '/vendor-credits/create', name: 'vendor-credits-create', side: BUY, contact: 'vendor-credit-vendor', ...line('vendor-credit') }],
  ['recurring invoices', { component: RecurringDocumentsView, path: '/recurring/create?type=invoice', side: SALE, ...recurring }],
  ['recurring bills', { component: RecurringDocumentsView, path: '/recurring/create?type=bill', side: BUY, ...recurring }],
]

describe('defaults on document forms', () => {
  it.each(forms)('%s take a contact’s terms and usable tax, into blank lines only', async (_name, form) => {
    const { wrapper, value, set } = await open(form.component, form.path, form.name, form.side)
    await set(form.contact, 21)
    expect(value(form.tax)).toBe(0)
    if (form.terms) expect(value(form.terms)).toBe(24)
    await set(form.contact, 20)
    expect(value(form.tax)).toBe(BOTH)
    if (form.terms) expect(value(form.terms)).toBe(23)
    await set(form.tax, form.side)
    await set(form.contact, 22)
    await set(form.contact, 20)
    expect(value(form.tax)).toBe(form.side)
    wrapper.unmount()
  })

  it.each(forms)('%s take an item’s usable pair', async (_name, form) => {
    const { wrapper, value, set } = await open(form.component, form.path, form.name, form.side)
    const pair = () => [value(form.tax), value(form.second)]
    await set(form.item, 30)
    expect(pair()).toEqual([BOTH, 0])
    await set(form.item, 35)
    expect(pair()).toEqual(form.keepsPriced ? [BOTH, 0] : [BOTH, form.side])
    expect(wrapper.html().includes('About 35') || wrapper.findAll('input').some((input) => input.element.value === 'About 35')).toBe(!form.keepsPriced)
    await set(form.item, 34)
    expect(pair()).toEqual(form.keepsPriced ? [BOTH, 0] : [0, 0])
    wrapper.unmount()
  })

  it.each(forms.filter(([, form]) => form.account))('%s take an account’s usable tax on a blank line only', async (_name, form) => {
    const { wrapper, value, set } = await open(form.component, form.path, form.name, form.side)
    await set(form.account!, 17)
    expect(value(form.tax)).toBe(0)
    await set(form.account!, 19)
    expect(value(form.tax)).toBe(BOTH)
    await set(form.tax, form.side)
    await set(form.account!, 18)
    await set(form.account!, 19)
    expect(value(form.tax)).toBe(form.side)
    wrapper.unmount()
  })

  it('sales receipts expand a bundle with each component’s usable tax', async () => {
    const form = forms[4][1]
    const { wrapper, value, set } = await open(form.component, form.path, form.name, form.side)
    await set(form.item, 36)
    expect([value(form.item), value(form.tax), value(form.second)]).toEqual([30, BOTH, 0])
    wrapper.unmount()
  })

  it.each([
    [1, 'bill-form', 'picker=tax-codes', 'bills'], [2, 'purchase-order-form', '/purchase-orders/tax-codes', 'purchase orders'],
    [3, 'vendor-credit-form', '/vendor-credits/classifications', 'vendor credits'], [4, 'estimate-form', '/estimates/locations', 'estimates'],
  ])('%i: a form whose picker was refused saves nothing (%s)', async (_n, formID, refuse, label) => {
    const form = forms.find(([name]) => name === label)![1]
    for (const failed of ['', refuse]) {
      const { wrapper, set, writes } = await open(form.component, form.path, form.name, form.side, failed)
      const target = () => wrapper.find(`[data-testid="${formID}"]`)
      if (failed) expect(wrapper.text()).toContain('Denied by section')
      if (target().exists()) {
        await set(form.contact, 20)
        if (failed && label === 'estimates') {
          expect(await comboLabels(wrapper.get(`[data-testid="${form.item}"]`))).toEqual(['No item'])
        } else if (!failed) {
          await set(form.item, 35)
        } else if (label === 'bills') {
          await set(form.account!, 19)
          await wrapper.get('[data-testid="bill-line-description"]').setValue('Manual purchase')
          await wrapper.get('[data-testid="bill-line-unit-price"]').setValue('12.00')
        }
        await target().trigger('submit')
        await flushPromises()
      }
      expect(writes.length > 0, failed || 'nothing refused').toBe(!failed)
      wrapper.unmount()
    }
  })

  it('names a recurring schedule’s contact even when it can no longer be chosen', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({
      items: [{ id: 'a', record_id: 'a', document_type: 'invoice', contact_id: 99, contact_name: 'Retired Client', name: 'Monthly', lines: [], frequency: 'monthly' }], meta: { page: 1, per_page: 25, total: 1, total_pages: 1 },
    })))
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:company/recurring', component: RecurringDocumentsView, name: 'recurring' }, { path: '/:rest(.*)*', component: { template: '<i />' }, name: 'staff-home' }] })
    await router.push('/acme/recurring')
    const wrapper = mount(RecurringDocumentsView, { global: { plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })], stubs: { AppShell: { template: '<main><slot /></main>' }, RouterLink: { template: '<a><slot /></a>' } } } })
    await flushPromises()
    await flushPromises()
    expect(wrapper.text()).toContain('Retired Client')
    wrapper.unmount()
  })

  it('fills a check with the chosen payee’s address, and only the last one chosen', async () => {
    const payees: Record<string, { account_no: string; billing_line1: string }> = { 20: { account_no: 'A-20', billing_line1: '20 Slow St' }, 21: { account_no: 'A-21', billing_line1: '21 Fast St' } }
    const waiting: Record<string, (ok: boolean) => void> = {}
    const writes: string[] = []
    vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
      const url = new URL(String(input), 'http://test.local')
      if ((init?.method ?? 'GET') !== 'GET') writes.push(url.pathname)
      const id = url.searchParams.get('payee_id')
      if (id) {
        const ok = await new Promise<boolean>((resolve) => { waiting[id] = resolve })
        return ok ? Response.json(payees[id]) : Response.json({ message: 'No payee' }, { status: 404 })
      }
      const kind = url.pathname.split('/').pop()!
      if (url.pathname.endsWith('/number')) return Response.json({ next_cheque_no: '7', duplicate: false })
      return Response.json({ kind, items: kind === 'contacts' ? [20, 21].map((n) => ({ id: n, display_name: `Payee ${n}`, is_vendor: true }))
        : kind === 'accounts' ? [{ id: 1, code: '1000', name: 'Bank', type: 'asset', subtype: 'bank', active: true }, { id: 2, code: '5000', name: 'Cost', type: 'expense', subtype: 'expense', active: true }] : [] })
    }))
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:company/cheques/create', component: ChequesView, name: 'cheques-create' }, { path: '/:rest(.*)*', component: { template: '<i />' }, name: 'staff-home' }] })
    await router.push('/acme/cheques/create')
    const wrapper = mount(ChequesView, { global: { plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })], stubs: { AppShell: { template: '<main><slot /></main>' }, RouterLink: { template: '<a><slot /></a>' }, AttachmentsPanel: true, DocumentPrintButton: true } } })
    for (let i = 0; i < 4; i++) await flushPromises()
    const payee = wrapper.get('[data-testid="cheque-payee"]')
    const text = (id: string) => wrapper.get<HTMLInputElement>(`[data-testid="${id}"]`).element.value
    await chooseCombo(payee, 20)
    await chooseCombo(payee, 21)
    waiting[21](true)
    await flushPromises()
    waiting[20](true)
    await flushPromises()
    await flushPromises()
    expect([text('cheque-payee-line1'), text('cheque-memo')]).toEqual(['21 Fast St', 'A-21'])
    await chooseCombo(payee, 20)
    waiting[20](true)
    await flushPromises()
    await flushPromises()
    expect([text('cheque-payee-line1'), text('cheque-memo')]).toEqual(['20 Slow St', 'A-21'])
    // A failed lookup says so and blocks the save.
    await chooseCombo(payee, 21)
    waiting[21](false)
    await flushPromises()
    await flushPromises()
    expect(wrapper.text()).toContain('No payee')
    await wrapper.get('[data-testid="cheque-form"]').trigger('submit')
    await flushPromises()
    expect(writes).toEqual([])
    wrapper.unmount()
  })
})
