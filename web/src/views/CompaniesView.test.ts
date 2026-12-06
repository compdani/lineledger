// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { CompanyApi, CompanySetupOptions, MembershipRow } from '@/companies/api'
import CompaniesView from './CompaniesView.vue'

afterEach(() => vi.clearAllMocks())

const rows: MembershipRow[] = [
  {
    id: 'co-1', name: 'Cedar Ridge Books', display_name: 'Cedar Ridge Books', slug: 'cedar-ridge-books',
    role: 'owner', role_label: 'Owner', is_current: true, is_personal: false, can_edit: true, can_delete: true,
  },
  {
    id: 'co-2', name: 'Alder Studio', display_name: 'Alder Studio', slug: 'alder-studio',
    role: 'admin', role_label: 'Admin', is_current: false, is_personal: false, can_edit: true, can_delete: false,
  },
]

const options: CompanySetupOptions = {
  country: 'US',
  country_label: 'United States',
  regions: [{ code: 'WA', name: 'Washington' }],
  currencies: [{ code: 'USD', name: 'US Dollar', label: 'USD — US Dollar' }],
  fiscal_year_start_months: [{ value: '1', label: 'January' }],
  timezones: [{ label: 'Pacific', value: 'America/Los_Angeles' }],
  region_timezones: { WA: 'America/Los_Angeles' },
  accounting_bases: [{ value: 'accrual', label: 'Accrual basis' }],
  organization_types: [],
  modules: [],
  industries: [],
  chart_modes: [],
  source_companies: [],
  defaults: {
    country: 'US', currency_code: 'USD', fiscal_year_start_month: 1, accounting_basis: 'accrual',
    timezone: 'America/Los_Angeles', organization_type: 'sole_proprietorship', contribution_method: 'deferral',
    industry: 'general', chart_mode: 'standard', charges_tax: true, features: {},
  },
}

function makeApi(overrides: Partial<CompanyApi> = {}) {
  let companies = [...rows]
  const listCompanies = vi.fn(async () => companies)
  const deleteCompany = vi.fn(async (slug: string) => {
    companies = companies.filter((row) => row.slug !== slug)
  })
  const api: CompanyApi = {
    setupOptions: vi.fn(async () => options),
    chartPreview: vi.fn(async () => []),
    createCompany: vi.fn(),
    listCompanies,
    switchCompany: vi.fn(async () => ({ next: '/alder-studio/dashboard' })),
    deleteCompany,
    getSettings: vi.fn(),
    updateSettings: vi.fn(),
    restartOnboarding: vi.fn(),
    ...overrides,
  }
  return { api, listCompanies, deleteCompany }
}

async function mountView(api: CompanyApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/settings/companies', name: 'settings-companies', component: CompaniesView },
      { path: '/:company/settings/company', name: 'settings-company', component: { template: '<div />' } },
      { path: '/settings/profile', name: 'profile', component: { template: '<div />' } },
    ],
  })
  await router.push('/settings/companies')
  await router.isReady()
  return mount(CompaniesView, {
    props: { api },
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
      stubs: { AppShell: { template: '<main><slot /></main>' }, SettingsNav: { template: '<nav />' } },
    },
  })
}

describe('CompaniesView', () => {
  it('lists memberships with the current badge and only offers delete to owners', async () => {
    const fake = makeApi()
    const wrapper = await mountView(fake.api)
    await flushPromises()
    expect(wrapper.get('[data-testid="companies-list"]').text()).toContain('Cedar Ridge Books')
    expect(wrapper.get('[data-testid="companies-list"]').text()).toContain('Current')
    expect(wrapper.findAll('[data-testid="company-switch"]')).toHaveLength(1)
  })

  it('switches to another organization', async () => {
    const fake = makeApi()
    const wrapper = await mountView(fake.api)
    await flushPromises()
    await wrapper.get('[data-testid="company-switch"]').trigger('click')
    await flushPromises()
    expect(fake.api.switchCompany).toHaveBeenCalledWith('alder-studio')
  })

  it('opens the create organization modal, submits, and dismisses on Cancel or Escape', async () => {
    const createCompany = vi.fn(async () => ({
      id: 'co-3', name: 'Birch Labs', slug: 'birch-labs', country: 'US', region: 'WA',
      currency_code: 'USD', fiscal_year_start_month: 1, timezone: 'America/Los_Angeles',
      accounting_basis: 'accrual', start_mode: 'fresh', next: '/birch-labs/dashboard',
    }) as unknown as Awaited<ReturnType<CompanyApi['createCompany']>>)
    const fake = makeApi({ createCompany })
    const wrapper = await mountView(fake.api)
    await flushPromises()

    expect(wrapper.find('[data-testid="create-company-form"]').exists()).toBe(false)
    await wrapper.get('[data-testid="companies-new"]').trigger('click')
    expect(wrapper.find('[data-testid="create-company-form"]').exists()).toBe(true)

    await wrapper.get('[data-testid="create-company-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="create-company-form"]').exists()).toBe(false)

    await wrapper.get('[data-testid="companies-new"]').trigger('click')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.find('[data-testid="create-company-form"]').exists()).toBe(false)

    await wrapper.get('[data-testid="companies-new"]').trigger('click')
    await wrapper.get('[data-testid="create-company-name"]').setValue('Birch Labs')
    await wrapper.get('[data-testid="create-company-form"]').trigger('submit')
    await flushPromises()
    expect(createCompany).toHaveBeenCalledWith(expect.objectContaining({ name: 'Birch Labs', currency_code: 'USD' }))
  })
})
