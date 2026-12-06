// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import {
  type CompanyCurrencySettings,
  type CurrencySettingsApi,
  type ManualRateInput,
} from '@/currencies/api'
import CurrencySettingsView from './CurrencySettingsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

function settings(overrides: Partial<CompanyCurrencySettings> = {}): CompanyCurrencySettings {
  return {
    home_currency: { code: 'CAD', name: 'Canadian Dollar', label: 'CAD — Canadian Dollar' },
    home_selectable: true,
    available: [{ code: 'GBP', name: 'British Pound', label: 'GBP — British Pound' }],
    currencies: [
      {
        id: 'usd',
        currency_code: 'USD',
        name: 'US Dollar',
        is_home: false,
        is_active: true,
        ar_account: { id: 11, code: '1100-USD', name: 'Accounts Receivable (USD)' },
      },
    ],
    revaluations: [],
    rates: [
      {
        id: 'rate-exact',
        shared: false,
        base_code: 'USD',
        quote_code: 'CAD',
        rate: '1.25000000',
        rate_date: '2026-11-20',
        source: 'manual',
      },
      {
        id: 'rate-shared',
        shared: true,
        base_code: 'EUR',
        quote_code: 'CAD',
        rate: '1.50000000',
        rate_date: '2026-11-18',
        source: 'api',
        provider: 'board',
      },
    ],
    ...overrides,
  }
}

function makeApi(initial: CompanyCurrencySettings) {
  let current = initial
  const getSettings = vi.fn(async () => current)
  const enableCurrency = vi.fn(async (_slug: string, code: string) => {
    current = settings({
      ...current,
      available: current.available.filter((option) => option.code !== code),
      currencies: [
        ...current.currencies,
        { id: code, currency_code: code, name: code, is_home: false, is_active: true },
      ],
    })
    return { currency_code: code }
  })
  const saveManualRate = vi.fn(async (_slug: string, input: ManualRateInput) => {
    current = settings({
      ...current,
      rates: [
        {
          id: 'rate-new',
          shared: false,
          base_code: input.currency_code,
          quote_code: 'CAD',
          rate: input.rate,
          rate_date: input.rate_date,
          source: 'manual',
        },
        ...current.rates,
      ],
    })
    return {
      id: 'rate-new',
      company_id: 'co',
      base_code: input.currency_code,
      quote_code: 'CAD',
      rate: input.rate,
      rate_date: input.rate_date,
      source: 'manual',
    }
  })
  const deactivateCurrency = vi.fn(async (_slug: string, id: string) => {
    const row = current.currencies.find((currency) => currency.id === id)
    current = settings({
      ...current,
      currencies: current.currencies.map((currency) =>
        currency.id === id ? { ...currency, is_active: false } : currency,
      ),
    })
    return { currency_code: row?.currency_code ?? '', is_active: false }
  })
  const runRevaluation = vi.fn(async (_slug: string, asOf: string) => {
    current = settings({
      ...current,
      revaluations: [
        {
          id: 1,
          as_of_date: asOf,
          rate_snapshot: { USD: '1.35' },
          journal_entry_id: 41,
          journal_entry_no: 'JE-41',
          reversal_entry_id: 42,
        },
      ],
    })
    return current.revaluations[0]
  })
  const api: CurrencySettingsApi = { getSettings, enableCurrency, deactivateCurrency, saveManualRate, runRevaluation }
  return { api, getSettings, enableCurrency, deactivateCurrency, saveManualRate, runRevaluation }
}

async function mountView(api: CurrencySettingsApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/settings/currencies', name: 'settings-currencies', component: CurrencySettingsView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/settings/currencies')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(CurrencySettingsView, {
    props: { api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return wrapper
}

describe('CurrencySettingsView', () => {
  it('shows the home currency, active mappings, and exact stored rates', async () => {
    const fake = makeApi(settings())
    const wrapper = await mountView(fake.api)

    expect(fake.getSettings).toHaveBeenCalledWith('acme')
    expect(wrapper.get('[data-testid="home-currency"]').text()).toContain('CAD — Canadian Dollar')
    expect(wrapper.get('[data-testid="ar-USD"]').text()).toBe('1100-USD')
    expect(wrapper.get('[data-testid="ap-USD"]').text()).toBe('')
    expect(wrapper.get('[data-testid="rate-rate-exact"]').text()).toBe('1.25000000')
    expect(wrapper.get('[data-testid="rate-table"]').text()).toContain('USD → CAD')
    expect(wrapper.get('[data-testid="rate-table"]').text()).toContain('Shared')
    expect(wrapper.get('[data-testid="currency-gaps"]').text()).toContain('manual rate takes precedence')
    expect(wrapper.text()).toContain('Deactivate')
    expect(wrapper.text()).toContain('Run revaluation')
  })

  it('enables a currency on the existing endpoint and saves the typed rate', async () => {
    const fake = makeApi(settings())
    const wrapper = await mountView(fake.api)

    await wrapper.get('[data-testid="enable-currency"]').setValue('GBP')
    await wrapper.get('[data-testid="enable-form"]').trigger('submit')
    await flushPromises()

    expect(fake.enableCurrency).toHaveBeenCalledWith('acme', 'GBP')
    expect(wrapper.text()).toContain('GBP enabled.')

    await wrapper.get('[data-testid="rate-currency"]').setValue('USD')
    await wrapper.get('[data-testid="rate-value"]').setValue('1.25000000')
    await wrapper.get('[data-testid="rate-date"]').setValue('2026-11-27')
    await wrapper.get('[data-testid="rate-form"]').trigger('submit')
    await flushPromises()

    expect(fake.saveManualRate).toHaveBeenCalledWith('acme', {
      currency_code: 'USD',
      rate: '1.25000000',
      rate_date: '2026-11-27',
    })
    expect(wrapper.get('[data-testid="rate-rate-new"]').text()).toBe('1.25000000')
  })

  it('hides the rate form until a foreign currency exists', async () => {
    const fake = makeApi(settings({ currencies: [], rates: [], available: [] }))
    const wrapper = await mountView(fake.api)
    expect(wrapper.get('[data-testid="no-foreign-currencies"]').text()).toContain('No foreign currencies')
    expect(wrapper.find('[data-testid="save-rate"]').exists()).toBe(false)
  })
})

describe('CurrencySettingsView deactivation and revaluation', () => {
  it('deactivates an active foreign currency', async () => {
    const fake = makeApi(settings())
    const wrapper = await mountView(fake.api)

    await wrapper.get('[data-testid="deactivate-USD"]').trigger('click')
    await flushPromises()

    expect(fake.deactivateCurrency).toHaveBeenCalledWith('acme', 'usd')
    expect(wrapper.text()).toContain('USD deactivated. Existing transactions are unaffected.')
    expect(wrapper.find('[data-testid="deactivate-USD"]').exists()).toBe(false)
  })

  it('runs a revaluation and shows the history row', async () => {
    const fake = makeApi(settings())
    const wrapper = await mountView(fake.api)

    await wrapper.get('[data-testid="revaluation-date"]').setValue('2026-11-30')
    await wrapper.get('[data-testid="revaluation-form"]').trigger('submit')
    await flushPromises()

    expect(fake.runRevaluation).toHaveBeenCalledWith('acme', '2026-11-30')
    expect(wrapper.text()).toContain('Home currency adjustment posted for 2026-11-30.')
    expect(wrapper.get('[data-testid="revaluation-table"]').text()).toContain('USD 1.35')
    expect(wrapper.get('[data-testid="revaluation-table"]').text()).toContain('JE-41')
  })
})
