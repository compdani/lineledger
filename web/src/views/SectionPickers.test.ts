// @vitest-environment happy-dom
import { comboLabels } from '@/components/ui/comboTestSupport'
import { openCombo } from '@/components/ui/comboTestUtils'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Component } from 'vue'
import { clearCompanyFeaturesCache } from '@/companies/features'
import { en } from '@/i18n/en'
import BillsView from './BillsView.vue'
import BudgetsView from './BudgetsView.vue'
import ChequesView from './ChequesView.vue'
import DepositsView from './DepositsView.vue'
import EstimatesView from './EstimatesView.vue'
import PurchaseOrdersView from './PurchaseOrdersView.vue'
import VendorCreditsView from './VendorCreditsView.vue'
import InventorySettingsView from './InventorySettingsView.vue'
import SalesOrdersView from './SalesOrdersView.vue'
import SettingsListsView from './SettingsListsView.vue'
import TransfersView from './TransfersView.vue'

const prefix = '/api/lineledger/companies/one-section'
const account = { id: 17, code: '4100', name: 'Scoped account', active: true, subtype: 'income', type: 'income' }
const bank = { id: 18, code: '1000', name: 'Scoped bank', active: true, subtype: 'bank', type: 'asset' }
const stock = { id: 19, code: '1400', name: 'Scoped inventory', active: true, subtype: 'inventory', type: 'asset' }
const customer = { id: 20, display_name: 'Scoped customer', is_customer: true, active: true }
const vendor = { id: 21, display_name: 'Scoped vendor' }
const tax = { id: 22, name: 'Scoped tax', code: 'ST', is_active: true, applies_to: 'both', rate: '5.00000' }
const term = { id: 23, name: 'Net 14', days: 14, is_active: true }
const items = (rows: unknown[] = []) => ({ items: rows })

function formRoutes(path: string, choices: Record<string, unknown>) {
  return Object.fromEntries(Object.entries(choices).map(([kind, body]) => [
    `${path}${kind}`, body,
  ]))
}

const dimensions = {
  classifications: items(),
  locations: items(),
}

const sales = {
  ...dimensions,
  accounts: items([account]),
  contacts: items([customer]),
  items: items(),
  'payment-terms': items([term]),
  'tax-codes': items([tax]),
}

const purchases = {
  ...sales,
  accounts: items([{ ...account, type: 'expense', subtype: 'expense' }]),
  contacts: items([vendor]),
}

async function mountAsSection(
  component: Component,
  path: string,
  name: string,
  allowed: Record<string, unknown>,
  fail: string[] = [],
) {
  const denied: string[] = []
  const requested: string[] = []
  const submissions: unknown[] = []
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://test.local')
    const method = init?.method ?? 'GET'
    const resource = url.pathname.slice(prefix.length)
    const key = resource + (url.searchParams.has('picker') ? `?picker=${url.searchParams.get('picker')}` : '')
    requested.push(`${method} ${key}`)
    const allowedKey = method === 'GET' ? key : `${method} ${key}`
    const expected = url.pathname.startsWith(`${prefix}/`) && Object.hasOwn(allowed, allowedKey)
    if (!expected) denied.push(`${method} ${url.pathname}`)
    if (!expected || fail.includes(key)) return Response.json({ message: 'Denied by section' }, { status: 403 })
    if (typeof init?.body === 'string') submissions.push(JSON.parse(init.body) as unknown)
    return Response.json(allowed[allowedKey])
  }))
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: `/:company${path.split('?')[0]}`, component, name },
      { path: '/:company', component: { template: '<div />' }, name: 'staff-home' },
    ],
  })
  await router.push(`/one-section${path}`)
  const wrapper = mount(component, {
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
      stubs: {
        AppShell: { template: '<main><slot /></main>' },
        SettingsNav: true,
        RouterLink: { template: '<a><slot /></a>' },
      },
    },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, denied, requested, submissions }
}

afterEach(() => {
  vi.unstubAllGlobals()
  clearCompanyFeaturesCache()
})

describe('page-owned form options with real API clients', () => {
  it.each([
    ['Estimates', EstimatesView, '/estimates/create', 'estimates-create', sales],
    ['Sales orders', SalesOrdersView, '/sales-orders/create', 'sales-orders-create', sales],
    ['Bills', BillsView, '/bills/create', 'purchases-bills-create', purchases],
    ['Purchase orders', PurchaseOrdersView, '/purchase-orders/create', 'purchase-orders-create', purchases],
  ] as const)('%s keeps the section member’s tax and terms visible', async (_label, component, path, name, choices) => {
    const page = path.split('/')[1]
    const urls = page === 'bills' ? '/bills/options?picker=' : `/form-options/${page}/`
    const { wrapper, denied } = await mountAsSection(component, path, name, {
      ...formRoutes(urls, choices),
      ...(page === 'bills' ? {
        '/bills/options': { today: '2026-11-30', payment_accounts: [], payment_methods: [], company_currency_code: 'USD' },
      } : {}),
      ...(page === 'purchase-orders' ? { '/purchase-orders': items() } : {}),
      '/features': { features: {} },
    })
    expect(denied).toEqual([])
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Net 14')
    if (page === 'estimates' || page === 'sales-orders') {
      const prefix = page === 'estimates' ? 'estimate' : 'sales-order'
      const labels = (kind: string) => comboLabels(wrapper.get(`[data-testid="${prefix}-line-${kind}"]`))
      expect((await labels('account')).join(' ')).toContain('Scoped account')
      expect((await labels('tax')).join(' ')).toMatch(/Scoped tax|ST/)
    } else if (page === 'bills' || page === 'purchase-orders') {
      const account = await openCombo(wrapper.get('[data-testid$="-line-account"]'))
      const tax = await openCombo(wrapper.get('[data-testid$="-line-tax"], [data-testid="bill-line-tax-code"]'))
      expect(account.text()).toContain('Scoped account')
      expect(tax.text()).toMatch(/Scoped tax|ST/)
    } else {
      expect(wrapper.text()).toContain('Scoped account')
      expect(wrapper.text()).toMatch(/Scoped tax|ST/)
    }
    wrapper.unmount()
  })

  it('blocks a sales order when its required tax picker returns 403', async () => {
    const failed = '/form-options/sales-orders/tax-codes'
    const { wrapper, requested, denied } = await mountAsSection(SalesOrdersView, '/sales-orders/create', 'sales-orders-create', {
      ...formRoutes('/form-options/sales-orders/', sales),
      '/features': { features: {} },
    }, [failed])
    expect(denied).toEqual([])
    expect(requested).toContain(`GET ${failed}`)
    expect(wrapper.text()).toContain('Denied by section')
    await wrapper.get('[data-testid="sales-order-form"]').trigger('submit')
    await flushPromises()
    expect(requested.every((request) => request.startsWith('GET '))).toBe(true)
    wrapper.unmount()
  })

  it('loads the Vendor Credits form with purchase-side tax codes', async () => {
    const choices = {
      ...dimensions, contacts: purchases.contacts, accounts: purchases.accounts,
      items: purchases.items, 'tax-codes': purchases['tax-codes'],
    }
    const { wrapper, denied } = await mountAsSection(VendorCreditsView, '/vendor-credits/create', 'vendor-credits-create', {
      ...formRoutes('/form-options/vendor-credits/', choices),
      '/vendor-credits': items(),
      '/features': { features: {} },
    })
    expect(denied).toEqual([])
    expect((await openCombo(wrapper.get('[data-testid="vendor-credit-vendor"]'))).text()).toContain('Scoped vendor')
    expect((await openCombo(wrapper.get('[data-testid="vendor-credit-line-tax"]'))).text()).toMatch(/Scoped tax|ST/)
    wrapper.unmount()
  })

  it.each([
    ['cheques', ChequesView, { '/cheques/number': { next_cheque_no: '15', duplicate: false } }],
    ['deposits', DepositsView, { '/deposits/undeposited-receipts': { ...items(), today: '2026-11-30', company_currency_code: 'USD' } }],
  ] as const)('loads Banking-only %s choices', async (purpose, component, endpoints) => {
    const { wrapper, denied } = await mountAsSection(component, `/${purpose}/create`, `${purpose}-create`, {
      ...formRoutes(`/form-options/${purpose}/`, {
        ...dimensions,
        accounts: items([bank]),
        contacts: items(),
        ...(purpose === 'cheques' ? { 'tax-codes': items([tax]) } : {}),
      }),
      '/features': { features: {} },
      ...endpoints,
    })
    expect(denied).toEqual([])
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Scoped bank')
    wrapper.unmount()
  })

  it('loads the Reports-only budget form', async () => {
    const { wrapper, denied } = await mountAsSection(BudgetsView, '/budgets/create', 'budgets-create', {
      ...formRoutes('/budgets/options?picker=', { ...dimensions, accounts: items([account]) }),
      '/budgets': items(),
      '/budgets/options': { fiscal_year_start_month: 1, today: '2026-11-30', default_fiscal_year: 2026 },
    })
    expect(denied).toEqual([])
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Scoped account')
    wrapper.unmount()
  })

  it('loads inventory settings with the Settings picker', async () => {
    const { wrapper, denied } = await mountAsSection(InventorySettingsView, '/inventory-settings', 'settings-inventory', {
      '/settings/inventory': { costing_method: 'weighted_average', default_inventory_asset_account_id: 19, default_cogs_account_id: 0 },
      '/settings/inventory?picker=accounts': items([stock]),
    })
    expect(denied).toEqual([])
    expect(wrapper.text()).toContain('Scoped inventory')
    wrapper.unmount()
  })

  it('loads transfer accounts with the Banking picker', async () => {
    const { wrapper, denied } = await mountAsSection(TransfersView, '/transfers/create', 'banking-transfers-create', {
      '/form-options/transfers/accounts': items([bank]),
      '/transfers': { ...items(), next_after: null, home_currency_code: 'USD' },
      '/banking/last-account': {},
    })
    expect(denied).toEqual([])
    expect(wrapper.text()).toContain('Scoped bank')
    wrapper.unmount()
  })
  it('offers tax-payable accounts with a blank default and keeps the operator’s choice', async () => {
    const agencies = '/reference-lists/tax-agencies'
    const payable = (id: number, code: string, name: string) => ({
      id, code, name, active: true, type: 'liability', subtype: 'tax_payable',
    })
    const { wrapper, denied, submissions } = await mountAsSection(SettingsListsView, '/settings/lists?tab=tax-agencies', 'settings-lists', {
      '/features': { features: {} },
      [agencies]: items(),
      '/reference-lists/tax-authorities': items(),
      '/settings/lists/tax-agencies/account-options': items([
        payable(31, '2300', 'First payable'),
        payable(32, '2301', 'Second payable'),
      ]),
      [`POST ${agencies}`]: {},
    })
    await wrapper.get('[data-testid="list-new"]').trigger('click')
    await flushPromises()
    const choice = wrapper.get<HTMLSelectElement>('#list-payable')
    expect(choice.element.value).toBe('0')
    expect(choice.text()).toContain('First payable')
    expect(choice.text()).toContain('Second payable')
    await wrapper.get('#list-name').setValue('City sales tax')
    await choice.setValue('32')
    await wrapper.get('[data-testid="list-editor"]').trigger('submit')
    await flushPromises()
    expect(denied).toEqual([])
    expect(submissions).toEqual([expect.objectContaining({ payable_account_id: 32 })])
    wrapper.unmount()
  })

})
