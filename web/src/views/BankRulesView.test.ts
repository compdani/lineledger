// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { BankRulesApiError, type BankRule, type BankRulesApi } from '@/banking/bankRulesApi'
import type { ContactRecord } from '@/contacts/api'
import { en } from '@/i18n/en'
import BankRulesView from './BankRulesView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.clearAllMocks()
})

function account(
  id: number,
  code: string,
  name: string,
  type: string,
  subtype: string,
  active = true,
): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: 'debit',
    description: '',
    active,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function contact(id: number, displayName: string, vendor = true, active = true): ContactRecord {
  return {
    id,
    display_name: displayName,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: false,
    is_vendor: vendor,
    is_employee: false,
    billing_line1: '',
    billing_line2: '',
    billing_city: '',
    billing_region: '',
    billing_postal_code: '',
    billing_country: '',
    shipping_line1: '',
    shipping_line2: '',
    shipping_city: '',
    shipping_region: '',
    shipping_postal_code: '',
    shipping_country: '',
    notes: '',
    active,
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
  }
}

const ACCOUNTS = [
  account(1, '1000', 'Chequing', 'asset', 'bank'),
  account(7, '6000', 'Utilities', 'expense', 'expense'),
  account(8, '1200', 'Receivable', 'asset', 'accounts_receivable'),
  account(9, '2000', 'Payable', 'liability', 'accounts_payable'),
  account(10, '1499', 'Undeposited', 'asset', 'undeposited_funds'),
  account(11, '3000', 'Equity', 'equity', 'equity'),
  account(12, '6100', 'Closed', 'expense', 'expense', false),
]

const HYDRO = contact(3, 'Hydro')
const CUSTOMER = contact(4, 'Northwind', false)

function rule(overrides: Partial<BankRule> = {}): BankRule {
  return {
    id: 4,
    name: 'Hydro',
    match_type: 'merchant_key',
    match_pattern: 'hydro bill',
    action_account_id: 7,
    action_contact_id: 3,
    priority: 0,
    is_active: true,
    ...overrides,
  }
}

function makeFake(initial: BankRule[] = [rule(), rule({ id: 5, name: 'Old stripe', match_type: 'contains', match_pattern: 'stripe', action_contact_id: null, priority: 10, is_active: false, action_account_id: 12 })]) {
  let rows = initial.map((item) => ({ ...item }))
  const list = vi.fn(async () => rows.map((item) => ({ ...item })))
  const create = vi.fn(async (_slug: string, payload: unknown) => {
    const next = rule({ id: 9, ...(payload as Partial<BankRule>) })
    rows = [...rows, next]
    return next
  })
  const update = vi.fn(async (_slug: string, id: number, payload: unknown) => {
    const next = rule({ id, ...(payload as Partial<BankRule>) })
    rows = rows.map((item) => (item.id === id ? next : item))
    return next
  })
  const remove = vi.fn(async (_slug: string, id: number) => {
    rows = rows.filter((item) => item.id !== id)
  })
  const listOptions = vi.fn(async () => ({
    accounts: ACCOUNTS,
    contacts: [HYDRO, CUSTOMER, contact(8, 'Retired vendor', true, false)],
  }))
  const api = { list, listOptions, get: vi.fn(), create, update, remove, createFromStatementLine: vi.fn() } as unknown as BankRulesApi
  return { api, list, listOptions, create, update, remove }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/banking/rules') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/banking/rules', name: 'banking-rules', component: BankRulesView },
      { path: '/:company/banking', name: 'banking', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en } })
  const wrapper = mount(BankRulesView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('BankRulesView', () => {
  it('lists rules for the current company and offers every match operator', async () => {
    rememberMe({
      id: 'user-1',
      email: 'ada@example.test',
      name: 'Ada',
      locale: 'en',
      audience: 'staff',
      companies: [
        { id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' },
        { id: 'c2', slug: 'north', name: 'North', role: 'owner' },
      ],
    })
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake)

    expect(wrapper.text()).toContain('Acme')
    expect(wrapper.get('[data-testid="bank-rules-back"]').attributes('href')).toBe('/acme/banking')
    expect(fake.list).toHaveBeenCalledWith('acme')
    expect(fake.listOptions).toHaveBeenCalledWith('acme')
    const rows = wrapper.findAll('[data-testid="bank-rule-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.text()).toContain('Same payee (ignores numbers and dates)')
    expect(rows[0]?.text()).toContain('hydro bill')
    expect(rows[0]?.text()).toContain('6000 — Utilities')
    expect(rows[0]?.get('[data-testid="bank-rule-vendor"]').text()).toBe('Hydro')
    expect(rows[0]?.get('[data-testid="bank-rule-enabled-4"]').text()).toBe('Active')
    expect(rows[1]?.text()).toContain('Contains')
    expect(rows[1]?.classes()).toContain('opacity-50')
    expect(rows[1]?.get('[data-testid="bank-rule-enabled-5"]').text()).toBe('Inactive')
    expect(rows[1]?.get('[data-testid="bank-rule-vendor"]').text()).toBe('—')

    await wrapper.get('[data-testid="new-bank-rule"]').trigger('click')
    const match = wrapper.get('[data-testid="bank-rule-match-type"]').text()
    expect(match).toContain('Contains')
    expect(match).toContain('Starts with')
    expect(match).toContain('Equals')
    expect(match).toContain('Matches regex')
    expect(match).toContain('Same payee (ignores numbers and dates)')
    await wrapper.get('[data-testid="bank-rule-account"]').trigger('click')
    const categories = wrapper.get('[role="listbox"]').text()
    expect(categories).toContain('6000 — Utilities')
    expect(categories).toContain('1000 — Chequing')
    expect(categories).not.toContain('Receivable')
    expect(categories).not.toContain('Payable')
    expect(categories).not.toContain('Undeposited')
    expect(categories).not.toContain('Equity')
    expect(categories).not.toContain('Closed')
    await wrapper.get('[data-testid="bank-rule-account"]').trigger('blur')
    await wrapper.get('[data-testid="bank-rule-contact"]').trigger('click')
    expect(wrapper.get('[role="listbox"]').text()).toContain('Hydro')
    expect(wrapper.get('[role="listbox"]').text()).toContain('Northwind')

    await router.push('/north/banking/rules')
    await flushPromises()
    expect(fake.list).toHaveBeenCalledWith('north')
    expect(wrapper.text()).toContain('North')
  })

  it('creates and updates a rule with category, payee, priority, and enabled state', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-bank-rule"]').trigger('click')
    await wrapper.get('[data-testid="bank-rule-form"]').trigger('submit')
    expect(wrapper.text()).toContain('Enter a rule name.')
    expect(fake.create).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="bank-rule-name"]').setValue('Stripe payouts')
    await wrapper.get('[data-testid="bank-rule-match-type"]').setValue('starts_with')
    await wrapper.get('[data-testid="bank-rule-pattern"]').setValue('STRIPE')
    await wrapper.get('[data-testid="bank-rule-account"]').setValue('Utilities')
    await wrapper.get('[data-testid="bank-rule-account"]').trigger('keydown', { key: 'Enter' })
    await wrapper.get('[data-testid="bank-rule-contact"]').setValue('Hydro')
    await wrapper.get('[data-testid="bank-rule-contact"]').trigger('keydown', { key: 'Enter' })
    await wrapper.get('[data-testid="bank-rule-priority"]').setValue('2')
    await wrapper.get('[data-testid="bank-rule-active"]').setValue(false)
    await wrapper.get('[data-testid="bank-rule-form"]').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledWith('acme', {
      name: 'Stripe payouts',
      match_type: 'starts_with',
      match_pattern: 'STRIPE',
      action_account_id: 7,
      action_contact_id: 3,
      priority: 2,
      is_active: false,
    })
    expect(wrapper.text()).toContain('Bank rule saved.')
    expect(wrapper.find('[data-testid="bank-rule-form"]').exists()).toBe(false)

    await wrapper.get('[data-testid="bank-rule-edit-4"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="bank-rule-name"]').element as HTMLInputElement).value).toBe('Hydro')
    expect((wrapper.get('[data-testid="bank-rule-match-type"]').element as HTMLSelectElement).value).toBe('merchant_key')
    expect(wrapper.get<HTMLInputElement>('[data-testid="bank-rule-account"]').element.value).toBe('6000 — Utilities')
    await new DOMWrapper(wrapper.get('[data-testid="bank-rule-contact"]').element.parentElement!).get('[aria-label="Clear selection"]').trigger('click')
    await wrapper.get('[data-testid="bank-rule-priority"]').setValue('1')
    await wrapper.get('[data-testid="bank-rule-form"]').trigger('submit')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledWith('acme', 4, expect.objectContaining({
      action_account_id: 7,
      action_contact_id: 0,
      priority: 1,
      is_active: true,
      match_type: 'merchant_key',
    }))
  })

  it('keeps an inactive category and payee available while editing', async () => {
    const fake = makeFake([
      rule({ action_account_id: 12, action_contact_id: 8, is_active: false }),
    ])
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="bank-rule-edit-4"]').trigger('click')
    await flushPromises()

    expect(wrapper.get<HTMLInputElement>('[data-testid="bank-rule-account"]').element.value).toBe('6100 — Closed')
    expect(wrapper.get<HTMLInputElement>('[data-testid="bank-rule-contact"]').element.value).toBe('Retired vendor')
  })

  it('shows field errors and deletes a rule without posting', async () => {
    const fake = makeFake()
    fake.create.mockRejectedValueOnce(
      new BankRulesApiError(422, 'The name field is required.', {
        data: { match_pattern: ['The match pattern is not a valid regular expression.'] },
      }),
    )
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-bank-rule"]').trigger('click')
    await wrapper.get('[data-testid="bank-rule-name"]').setValue('Lookahead')
    await wrapper.get('[data-testid="bank-rule-match-type"]').setValue('regex')
    await wrapper.get('[data-testid="bank-rule-pattern"]').setValue('(?=cheque)')
    await wrapper.get('[data-testid="bank-rule-account"]').setValue('Utilities')
    await wrapper.get('[data-testid="bank-rule-account"]').trigger('keydown', { key: 'Enter' })
    await wrapper.get('[data-testid="bank-rule-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('The match pattern is not a valid regular expression.')

    const form = wrapper.get('[data-testid="bank-rule-form"]')
    form.element.closest('dialog')?.dispatchEvent(new Event('cancel', { cancelable: true }))
    await flushPromises()
    expect(wrapper.find('[data-testid="bank-rule-form"]').exists()).toBe(false)
    await wrapper.get('[data-testid="bank-rule-delete-4"]').trigger('click')
    await wrapper.get('[data-testid="bank-rule-delete-yes-4"]').trigger('click')
    await flushPromises()
    expect(fake.remove).toHaveBeenCalledWith('acme', 4)
    expect(wrapper.text()).toContain('Bank rule deleted.')
    expect(wrapper.text()).not.toContain('hydro bill')
    expect(wrapper.findAll('[data-testid="bank-rule-row"]')).toHaveLength(1)
  })

})
