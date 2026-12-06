// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import {
  CompanyApiError,
  type ChartAccount,
  type CompanyApi,
  type CompanySetupOptions,
  type CreatedCompany,
} from '@/companies/api'
import { en } from '@/i18n/en'
import CompanySetupView from './CompanySetupView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.clearAllMocks()
})

const options: CompanySetupOptions = {
  country: 'US',
  country_label: 'United States',
  regions: [
    { code: 'CA', name: 'California' },
    { code: 'WA', name: 'Washington' },
  ],
  currencies: [
    { code: 'USD', name: 'US Dollar', label: 'USD — US Dollar' },
    { code: 'EUR', name: 'Euro', label: 'EUR — Euro' },
  ],
  fiscal_year_start_months: [
    { value: '1', label: 'January' },
    { value: '7', label: 'July' },
  ],
  timezones: [
    { label: 'Pacific Time (US)', value: 'America/Los_Angeles' },
    { label: 'Eastern Time (US & Canada)', value: 'America/New_York' },
  ],
  region_timezones: { WA: 'America/Los_Angeles', CA: 'America/Los_Angeles' },
  accounting_bases: [
    { value: 'accrual', label: 'Accrual basis' },
    { value: 'cash', label: 'Cash basis' },
  ],
  organization_types: [
    { value: 'sole_proprietorship', label: 'Sole proprietorship', description: 'One owner.', help: '' },
    { value: 'non_profit', label: 'Non-profit', description: 'Not-for-profit.', help: '' },
  ],
  modules: [
    { key: 'features_inventory', label: 'Inventory', description: 'Stock.', default: false },
    { key: 'features_fixed_assets', label: 'Fixed assets', description: 'Assets.', default: false },
    { key: 'features_estimates', label: 'Estimates', description: 'Quotes.', default: false },
  ],
  industries: [
    { value: 'general', label: 'General business', description: 'Balanced.', recommended_features: {} },
    {
      value: 'retail',
      label: 'Retail',
      description: 'Merchandise.',
      recommended_features: { inventory: true, fixed_assets: true, estimates: false },
    },
  ],
  chart_modes: [
    { value: 'standard', label: 'Standardized accounts', help: 'Industry layer.' },
    { value: 'copy', label: 'Copy an existing organization', help: 'Copy a chart.' },
    { value: 'minimal', label: 'Start minimal', help: 'Core only.' },
  ],
  source_companies: [{ id: 'source-1', name: 'Alder Studio', slug: 'alder-studio' }],
  defaults: {
    country: 'US',
    currency_code: 'USD',
    fiscal_year_start_month: 1,
    accounting_basis: 'accrual',
    timezone: 'America/New_York',
    organization_type: 'sole_proprietorship',
    contribution_method: 'deferral',
    industry: 'general',
    chart_mode: 'standard',
    charges_tax: true,
    features: { features_inventory: false, features_fixed_assets: false, features_estimates: false },
  },
}

const preview: ChartAccount[] = [
  { code: '1000', name: 'Checking', subtype: 'bank', type: 'asset', is_system: false, locked: true, default_selected: true },
  { code: '2200', name: 'Sales Tax Payable', subtype: 'tax_payable', type: 'liability', is_system: true, locked: true, default_selected: true },
  { code: '4000', name: 'Merchandise Sales', subtype: 'income', type: 'income', is_system: false, locked: false, default_selected: true },
  { code: '6000', name: 'Advertising', subtype: 'expense', type: 'expense', is_system: false, locked: false, default_selected: true },
]

const created: CreatedCompany = {
  id: 'co-1',
  name: 'Cedar Ridge Trading',
  slug: 'cedar-ridge-trading',
  country: 'US',
  region: 'WA',
  currency_code: 'USD',
  fiscal_year_start_month: 1,
  timezone: 'America/Los_Angeles',
  accounting_basis: 'accrual',
  industry: 'retail',
  setup_completed_at: '2026-11-28T00:00:00Z',
  updated: '2026-11-28 00:00:00.000Z',
  capabilities: { form_1099: true, vendor_1099_tracking: true },
  next: '/cedar-ridge-trading/dashboard',
}

function staff(companies: Array<{ id: string; slug: string; name: string; role: string }>) {
  rememberMe({
    id: 'user-1',
    email: 'owner@example.test',
    name: 'Owner',
    locale: 'en',
    audience: 'staff',
    companies,
  })
}

function makeApi(overrides: Partial<CompanyApi> = {}) {
  const setupOptions = vi.fn(async () => options)
  const chartPreview = vi.fn(async () => preview)
  const createCompany = vi.fn(async (_payload: unknown) => created)
  const api: CompanyApi = {
    setupOptions,
    chartPreview,
    createCompany,
    listCompanies: vi.fn(async () => []),
    switchCompany: vi.fn(),
    deleteCompany: vi.fn(),
    getSettings: vi.fn(),
    updateSettings: vi.fn(),
    restartOnboarding: vi.fn(),
    ...overrides,
  }
  return { setupOptions, chartPreview, createCompany, api }
}

async function mountView(api: CompanyApi, path = '/welcome') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/welcome', name: 'welcome', component: CompanySetupView },
      { path: '/companies/new', name: 'companies-new', component: CompanySetupView },
      { path: '/companies', name: 'companies', component: { template: '<div />' } },
      { path: '/companies/restore', name: 'companies-restore', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
      { path: '/:company/import-from-quickbooks', name: 'quickbooks-import', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(CompanySetupView, {
    props: { api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

async function toStepThree(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'], name = 'Cedar Ridge Trading') {
  await wrapper.get('[data-testid="company-name"]').setValue(name)
  await wrapper.get('[data-testid="company-region"]').setValue('WA')
  await wrapper.get('[data-testid="setup-next"]').trigger('click')
  await wrapper.get('[data-testid="setup-next"]').trigger('click')
}

describe('CompanySetupView', () => {
  it('runs the full fresh wizard with industry, recommended modules, tax and chart selection', async () => {
    staff([])
    const fake = makeApi()
    const { wrapper, router } = await mountView(fake.api)

    expect(wrapper.get('[data-testid="setup-step-one"]')).toBeTruthy()
    await toStepThree(wrapper)
    expect(wrapper.get('[data-testid="setup-step-three"]')).toBeTruthy()

    await wrapper.get('[data-testid="industry-retail"]').setValue(true)
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-four"]')).toBeTruthy()
    expect((wrapper.get('[data-testid="wizard-features-inventory"]').element as HTMLInputElement).checked).toBe(true)
    expect((wrapper.get('[data-testid="wizard-features-fixed-assets"]').element as HTMLInputElement).checked).toBe(true)
    expect((wrapper.get('[data-testid="wizard-features-estimates"]').element as HTMLInputElement).checked).toBe(false)

    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="wizard-tax-number"]').setValue('WA-123')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="start-date"]').setValue('2026-01-01')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await flushPromises()

    expect(fake.chartPreview).toHaveBeenCalledWith({
      industry: 'retail',
      chart_mode: 'standard',
      organization_type: 'sole_proprietorship',
      charges_tax: true,
      features: expect.objectContaining({ inventory: true, fixed_assets: true, estimates: false }),
    })
    expect(wrapper.get('[data-testid="setup-step-seven"]')).toBeTruthy()
    expect((wrapper.get('[data-testid="chart-account-1000"]').element as HTMLInputElement).disabled).toBe(true)
    await wrapper.get('[data-testid="chart-account-6000"]').setValue(false)
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-eight"]').text()).toContain('Cedar Ridge Trading')
    expect(wrapper.get('[data-testid="setup-step-eight"]').text()).toContain('Retail')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.createCompany).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Cedar Ridge Trading',
      region: 'WA',
      accounting_basis: 'accrual',
      industry: 'retail',
      chart_mode: 'standard',
      charges_tax: true,
      tax_number: 'WA-123',
      selected_accounts: ['1000', '2200', '4000'],
      features_inventory: true,
      features_fixed_assets: true,
      features_estimates: false,
    }))
    expect(router.currentRoute.value.fullPath).toBe('/cedar-ridge-trading/dashboard')
  })

  it('starts an import from step six without chart review', async () => {
    staff([{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }])
    const fake = makeApi()
    fake.createCompany.mockResolvedValue({ ...created, next: '/import-ready-co/import-from-quickbooks?mode=full_history' })
    const { wrapper, router } = await mountView(fake.api, '/companies/new')

    await toStepThree(wrapper, 'Import Ready Co')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="start-mode-import"]').setValue(true)
    await wrapper.get('[data-testid="import-mode-history"]').setValue(true)
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await flushPromises()

    expect(fake.chartPreview).not.toHaveBeenCalled()
    expect(fake.createCompany).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Import Ready Co',
      start_mode: 'import',
      import_mode: 'full_history',
      industry: 'general',
      chart_mode: 'standard',
    }))
    expect(fake.createCompany.mock.calls[0]?.[0]).not.toHaveProperty('selected_accounts')
    expect(router.currentRoute.value.fullPath).toBe('/import-ready-co/import-from-quickbooks?mode=full_history')
  })

  it('opens restore from step six without creating a company', async () => {
    staff([])
    const fake = makeApi()
    const { wrapper, router } = await mountView(fake.api)
    await toStepThree(wrapper)
    for (let step = 3; step < 6; step++) {
      await wrapper.get('[data-testid="setup-next"]').trigger('click')
    }
    await wrapper.get('[data-testid="start-mode-restore"]').setValue(true)
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/companies/restore')
    expect(fake.createCompany).not.toHaveBeenCalled()
  })

  it('copies from an authorized source and hides the industry list', async () => {
    staff([])
    const fake = makeApi()
    const { wrapper } = await mountView(fake.api)
    await toStepThree(wrapper)

    await wrapper.get('[data-testid="chart-mode-copy"]').setValue(true)
    expect(wrapper.find('[data-testid="wizard-industry"]').exists()).toBe(false)
    await wrapper.get('[data-testid="wizard-source-company"]').setValue('source-1')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await flushPromises()

    expect(fake.chartPreview).toHaveBeenCalledWith(expect.objectContaining({
      chart_mode: 'copy',
      source_company_id: 'source-1',
    }))
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.createCompany).toHaveBeenCalledWith(expect.objectContaining({
      chart_mode: 'copy',
      source_company_id: 'source-1',
    }))
  })

  it('requires a source when copying and a name and state on step one', async () => {
    staff([])
    const fake = makeApi()
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-one"]').text()).toContain('Enter an organization name')
    await wrapper.get('[data-testid="company-name"]').setValue('Acme')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-one"]').text()).toContain('Select a state')
    await wrapper.get('[data-testid="company-region"]').setValue('WA')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="chart-mode-copy"]').setValue(true)
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-three"]').text()).toContain('Choose an organization to copy accounts from.')
    expect(fake.createCompany).not.toHaveBeenCalled()
  })

  it('shows server field errors from a reserved name', async () => {
    staff([])
    const fake = makeApi({
      createCompany: vi.fn(async () => {
        throw new CompanyApiError(422, 'The given data was invalid.', {}, {
          name: ['This company name is reserved and cannot be used.'],
        })
      }),
    })
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="company-name"]').setValue('Settings')
    await wrapper.get('[data-testid="company-region"]').setValue('WA')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[data-testid="setup-step-one"]').text()).toContain('This company name is reserved and cannot be used.')
  })

  it('jumps back to a completed step but never forward', async () => {
    staff([])
    const { wrapper } = await mountView(makeApi().api)
    await toStepThree(wrapper)
    expect(wrapper.get('[data-testid="setup-step-three"]')).toBeTruthy()

    await wrapper.get('[data-testid="setup-step-1"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-one"]')).toBeTruthy()
    expect(wrapper.get('[data-testid="setup-step-3"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-two"]')).toBeTruthy()
    await wrapper.get('[data-testid="setup-back"]').trigger('click')
    expect(wrapper.find('[data-testid="setup-step-one"]').exists()).toBe(true)
  })

  it('validates the tax number before leaving the sales tax step', async () => {
    staff([])
    const { wrapper } = await mountView(makeApi().api)
    await toStepThree(wrapper)
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-five"]')).toBeTruthy()

    await wrapper.get('[data-testid="wizard-tax-number"]').setValue('x'.repeat(51))
    await wrapper.get('[data-testid="setup-next"]').trigger('click')
    expect(wrapper.get('[data-testid="setup-step-five"]')).toBeTruthy()
    expect(wrapper.text()).toContain('50 characters or fewer')
  })

  it('redirects /welcome to the picker once the user belongs to a company', async () => {
    staff([{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }])
    const fake = makeApi()
    const { router } = await mountView(fake.api)
    expect(router.currentRoute.value.fullPath).toBe('/companies')
  })
})
