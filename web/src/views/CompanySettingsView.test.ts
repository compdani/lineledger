// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import {
  CompanyApiError,
  type CompanyApi,
  type CompanySettings,
  type CompanySetupOptions,
  type SaveLease,
  type UpdateCompanySettingsPayload,
} from '@/companies/api'
import type {
  CompanyAdminApi,
  CompanyBranding,
  CompanyInvitation,
  CompanyMember,
  CreateInvitationPayload,
  UpdateBrandingPayload,
  UpdateMemberPayload,
} from '@/companies/admin'
import type { EditLease, EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import CompanySettingsView from './CompanySettingsView.vue'

afterEach(() => {
  clearRememberedMe()
  sessionStorage.clear()
  vi.clearAllMocks()
})

const options: CompanySetupOptions = {
  country: 'US',
  country_label: 'United States',
  regions: [
    { code: 'CA', name: 'California' },
    { code: 'OR', name: 'Oregon' },
    { code: 'WA', name: 'Washington' },
  ],
  currencies: [{ code: 'USD', name: 'US Dollar', label: 'USD — US Dollar' }],
  fiscal_year_start_months: [
    { value: '1', label: 'January' },
    { value: '7', label: 'July' },
  ],
  timezones: [
    { label: 'Pacific Time (US)', value: 'America/Los_Angeles' },
    { label: 'Eastern Time (US & Canada)', value: 'America/New_York' },
  ],
  region_timezones: { WA: 'America/Los_Angeles', CA: 'America/Los_Angeles', OR: 'America/Los_Angeles' },
  accounting_bases: [
    { value: 'accrual', label: 'Accrual basis' },
    { value: 'cash', label: 'Cash basis' },
  ],
  organization_types: [
    {
      value: 'sole_proprietorship',
      label: 'Sole proprietorship',
      description: 'An unincorporated business with one owner.',
      help: '',
    },
  ],
  modules: [],
  industries: [
    { value: 'general', label: 'General business', description: 'General.', recommended_features: {} },
  ],
  chart_modes: [{ value: 'standard', label: 'Standardized accounts', help: '' }],
  source_companies: [],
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
    features: {},
  },
}

function settings(overrides: Partial<CompanySettings> = {}): CompanySettings {
  return {
    id: 'co-1',
    name: 'Cedar Ridge Trading',
    slug: 'cedar-ridge-trading',
    country: 'US',
    region: 'WA',
    currency_code: 'USD',
    fiscal_year_start_month: 1,
    timezone: 'America/Los_Angeles',
    accounting_basis: 'accrual',
    industry: 'general',
    setup_completed_at: '2026-11-28T00:00:00Z',
    updated: '2026-11-28 00:00:00.000Z',
    capabilities: { form_1099: true, vendor_1099_tracking: true },
    lock_date: '',
    warn_date: '',
    ...overrides,
  }
}

function makeApi(initial: CompanySettings = settings()) {
  let current = initial
  const getSettings = vi.fn(async () => current)
  const updateSettings = vi.fn(async (_slug: string, payload: UpdateCompanySettingsPayload, _lease?: SaveLease) => {
    current = settings({
      ...current,
      name: payload.name ?? current.name,
      slug: payload.name === 'Cedar Ridge Holdings' ? 'cedar-ridge-holdings' : current.slug,
      region: payload.region ?? current.region,
      fiscal_year_start_month: payload.fiscal_year_start_month ?? current.fiscal_year_start_month,
      accounting_basis: payload.accounting_basis ?? current.accounting_basis,
      lock_date: payload.lock_date ?? current.lock_date,
      warn_date: payload.warn_date ?? current.warn_date,
      updated: '2026-11-28 01:00:00.000Z',
    })
    return current
  })
  return {
    getSettings,
    updateSettings,
    api: {
      setupOptions: vi.fn(async () => options),
      chartPreview: vi.fn(async () => []),
      createCompany: vi.fn(),
      listCompanies: vi.fn(async () => []),
      switchCompany: vi.fn(),
      deleteCompany: vi.fn(),
      getSettings,
      updateSettings,
      restartOnboarding: vi.fn(async () => ({ updated: initial.updated })),
    } as CompanyApi,
  }
}

function makeLocks(lease: EditLease = { acquired: true, token: 'lease-token', version: 'lease-version' }) {
  const acquire = vi.fn(async () => lease)
  const heartbeat = vi.fn(async () => ({ status: 'held' }))
  const release = vi.fn(async () => undefined)
  return {
    acquire,
    heartbeat,
    release,
    locks: { acquire, heartbeat, release } as EditLocksApi,
  }
}

function makeAdmin() {
  const members: CompanyMember[] = [
    {
      user_id: 'user-1',
      name: 'Owner',
      email: 'owner@example.test',
      role: 'owner',
      sections: ['customers', 'settings'],
      custom_sections: [],
      is_owner: true,
      membership_since: '2026-11-01T00:00:00Z',
    },
    {
      user_id: 'user-2',
      name: 'Morgan Member',
      email: 'morgan@example.test',
      role: 'accountant',
      sections: ['customers', 'reports'],
      custom_sections: [],
      is_owner: false,
      membership_since: '2026-11-02T00:00:00Z',
    },
  ]
  const invitations: CompanyInvitation[] = []
  const branding: CompanyBranding = {
    brand_name: 'Cedar Ridge',
    brand_initials: 'CR',
    brand_text_color: '#ffffff',
    brand_background_color: '#18181b',
    document_logo_max_height: 64,
  }
  const listMembers = vi.fn(async () => members)
  const updateMember = vi.fn(async (_slug: string, userId: string, payload: UpdateMemberPayload, _lease?: SaveLease) => {
    const member = members.find((item) => item.user_id === userId) ?? members[1]
    return {
      ...member,
      role: payload.role,
      custom_sections: (payload.sections ?? []) as CompanyMember['custom_sections'],
      sections: payload.role === 'custom' ? payload.sections ?? [] : member.sections,
    }
  })
  const removeMember = vi.fn(async () => undefined)
  const listInvitations = vi.fn(async () => invitations)
  const createInvitation = vi.fn(async (_slug: string, payload: CreateInvitationPayload, _lease?: SaveLease) => {
    const created: CompanyInvitation = {
      id: 'inv-1',
      email: payload.email,
      role: payload.role,
      sections: payload.sections ?? [],
      invited_by_name: 'Owner',
      created_at: '2026-11-28T00:00:00Z',
      expires_at: '2026-12-01T00:00:00Z',
      status: 'pending',
      expired: false,
      email_sent: true,
    }
    invitations.splice(0, invitations.length, created)
    return created
  })
  const resendInvitation = vi.fn(async (_slug: string, id: string) => invitations.find((item) => item.id === id) ?? invitations[0])
  const revokeInvitation = vi.fn(async () => {
    invitations.splice(0, invitations.length)
  })
  const getBranding = vi.fn(async () => ({ branding, updated: '2026-11-28 00:00:00.000Z' }))
  const updateBranding = vi.fn(async (_slug: string, payload: UpdateBrandingPayload) => {
    Object.assign(branding, {
      brand_name: payload.brand_name ?? branding.brand_name,
      brand_initials: payload.brand_initials ?? branding.brand_initials,
      brand_text_color: payload.brand_text_color ?? branding.brand_text_color,
      brand_background_color: payload.brand_background_color ?? branding.brand_background_color,
      document_logo_max_height: payload.document_logo_max_height ?? branding.document_logo_max_height,
    })
    return { branding, updated: '2026-11-28 02:00:00.000Z' }
  })
  const uploadBrandingLogo = vi.fn(async () => {
    branding.document_logo_url = '/api/lineledger/companies/acme/branding/logo/document_logo'
    return { branding, updated: '2026-11-28 03:00:00.000Z' }
  })
  const deleteBrandingLogo = vi.fn(async () => {
    delete branding.document_logo_url
    return { branding, updated: '2026-11-28 04:00:00.000Z' }
  })
  const fetchBrandingLogo = vi.fn(async () => new Blob(['logo'], { type: 'image/png' }))
  return {
    members,
    invitations,
    branding,
    api: {
      listMembers,
      updateMember,
      removeMember,
      listInvitations,
      createInvitation,
      resendInvitation,
      revokeInvitation,
      getBranding,
      updateBranding,
      uploadBrandingLogo,
      deleteBrandingLogo,
      fetchBrandingLogo,
    } as CompanyAdminApi,
    listMembers,
    updateMember,
    removeMember,
    listInvitations,
    createInvitation,
    resendInvitation,
    revokeInvitation,
    getBranding,
    updateBranding,
    uploadBrandingLogo,
  }
}

async function mountView(api: CompanyApi, locks: EditLocksApi, path = '/acme/settings/company', admin?: CompanyAdminApi) {
  rememberMe({
    id: 'user-1',
    email: 'owner@example.test',
    name: 'Owner',
    locale: 'en',
    audience: 'staff',
    companies: [{ id: 'co-1', slug: 'acme', name: 'Cedar Ridge Trading', role: 'owner' }],
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/settings/company', name: 'settings-company', component: CompanySettingsView },
      { path: '/:company/settings/invoices', name: 'settings-invoices', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
      { path: '/settings/companies', name: 'settings-companies', component: { template: '<div />' } },
      { path: '/two-factor-confirm', name: 'two-factor-reconfirm', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(CompanySettingsView, {
    props: { api, locks, ...(admin ? { admin } : {}) },
    global: { plugins: [router, i18n], stubs: { SettingsNav: true } },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('CompanySettingsView', () => {
  it('deletes the company only after the exact name and owner gate', async () => {
    const fake = makeApi()
    const lockFake = makeLocks()
    const { wrapper, router } = await mountView(fake.api, lockFake.locks)
    const button = wrapper.get('[data-testid="settings-delete-company"]')
    expect((button.element as HTMLButtonElement).disabled).toBe(true)
    await wrapper.get('[data-testid="settings-delete-company-name"]').setValue('Cedar Ridge Trading')
    expect((wrapper.get('[data-testid="settings-delete-company"]').element as HTMLButtonElement).disabled).toBe(false)
    await wrapper.get('[data-testid="settings-delete-company"]').trigger('click')
    await flushPromises()
    expect(fake.api.deleteCompany).toHaveBeenCalledWith('cedar-ridge-trading', 'Cedar Ridge Trading')
    expect(router.currentRoute.value.name).toBe('settings-companies')
  })

  it('shows the settings read-only without taking the lease', async () => {
    const fake = makeApi()
    const current = await fake.api.getSettings('acme')
    fake.getSettings.mockResolvedValue({ ...current, can_write: false })
    const lockFake = makeLocks()
    const { wrapper } = await mountView(fake.api, lockFake.locks)
    expect(lockFake.acquire).not.toHaveBeenCalled()
    expect((wrapper.get('[data-testid="settings-save"]').element as HTMLButtonElement).disabled).toBe(true)
    await wrapper.get('[data-testid="company-settings-form"]').trigger('submit')
    expect(fake.updateSettings).not.toHaveBeenCalled()
  })

  it('loads, takes the company lease, and saves with the expected version', async () => {
    const fake = makeApi()
    const lockFake = makeLocks()
    const { wrapper, router } = await mountView(fake.api, lockFake.locks)

    expect(fake.getSettings).toHaveBeenCalledWith('acme')
    expect(lockFake.acquire).toHaveBeenCalledWith('acme', 'companies', 'co-1', false)
    expect((wrapper.get('[data-testid="settings-name"]').element as HTMLInputElement).value).toBe(
      'Cedar Ridge Trading',
    )

    await wrapper.get('[data-testid="settings-name"]').setValue('Cedar Ridge Holdings')
    await wrapper.get('[data-testid="settings-region"]').setValue('OR')
    await wrapper.get('[data-testid="settings-basis"]').setValue('cash')
    await wrapper.get('[data-testid="settings-lock-date"]').setValue('2026-01-31')
    await wrapper.get('[data-testid="company-settings-form"]').trigger('submit')
    await flushPromises()

    expect(fake.updateSettings).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        name: 'Cedar Ridge Holdings',
        region: 'OR',
        accounting_basis: 'cash',
        lock_date: '2026-01-31',
        warn_date: '',
        expected_updated: '2026-11-28 00:00:00.000Z',
      }),
      { token: 'lease-token', version: 'lease-version' },
    )
    expect(wrapper.text()).toContain('Company settings saved.')
    expect(router.currentRoute.value.path).toBe('/cedar-ridge-holdings/settings/company')
    expect((wrapper.get('[data-testid="settings-name"]').element as HTMLInputElement).value).toBe(
      'Cedar Ridge Holdings',
    )
  })

  it('blocks the form and offers a takeover while another member holds the lease', async () => {
    const fake = makeApi()
    const lockFake = makeLocks({
      acquired: false,
      holder_name: 'Ada',
      message: 'Ada is editing this company. Try again when they are done.',
    })
    const { wrapper } = await mountView(fake.api, lockFake.locks)

    expect(wrapper.get('[data-testid="settings-locked"]').text()).toContain('Ada is editing this company')
    expect((wrapper.get('[data-testid="settings-save"]').element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.get('[data-testid="settings-takeover"]').trigger('click')
    await flushPromises()
    expect(lockFake.acquire).toHaveBeenLastCalledWith('acme', 'companies', 'co-1', true)
  })

  it('reloads on a stale settings conflict', async () => {
    const fake = makeApi()
    const conflict = new CompanyApiError(409, 'The company changed since you opened it. Reload before saving.')
    fake.updateSettings.mockRejectedValueOnce(conflict)
    const { wrapper } = await mountView(fake.api, makeLocks().locks)

    await wrapper.get('[data-testid="settings-name"]').setValue('Stale Name')
    await wrapper.get('[data-testid="company-settings-form"]').trigger('submit')
    await flushPromises()

    expect(fake.getSettings).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('The company changed since you opened it.')
  })

  it('shows field errors from the server', async () => {
    const fake = makeApi()
    fake.updateSettings.mockRejectedValueOnce(
      new CompanyApiError(422, 'The given data was invalid.', {}, {
        warn_date: ['The warning date must be on or after the lock date.'],
      }),
    )
    const { wrapper } = await mountView(fake.api, makeLocks().locks)

    await wrapper.get('[data-testid="company-settings-form"]').trigger('submit')
    await flushPromises()

    expect(wrapper.text()).toContain('The warning date must be on or after the lock date.')
  })


  it('hides module switches whose section the site operator disabled', async () => {
    const fake = makeApi(settings({ sections: { employees: false, inventory: true, fundraising: false } }))
    const { wrapper } = await mountView(fake.api, makeLocks().locks)

    expect(wrapper.find('[data-testid="settings-features-employees"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="settings-features-inventory"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="settings-features-fundraising"]').exists()).toBe(false)
  })

  it('saves the module switches from the Features fieldset', async () => {
    const fake = makeApi(settings({ features_employees: false, features_classes: false }))
    const { wrapper } = await mountView(fake.api, makeLocks().locks)

    await wrapper.get('[data-testid="settings-features-employees"]').setValue(true)
    await wrapper.get('[data-testid="settings-features-inventory"]').setValue(true)
    await wrapper.get('[data-testid="settings-features-classes"]').setValue(true)
    await wrapper.get('[data-testid="settings-features-budgets"]').setValue(true)
    await wrapper.get('[data-testid="company-settings-form"]').trigger('submit')
    await flushPromises()

    expect(fake.updateSettings).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        features_employees: true,
        features_inventory: true,
        features_classes: true,
        features_budgets: true,
      }),
      { token: 'lease-token', version: 'lease-version' },
    )
  })
})

describe('CompanySettingsView administration tabs', () => {
  it('lists members and saves a custom section selection with the edit lease', async () => {
    const fake = makeAdmin()
    const { wrapper } = await mountView(makeApi().api, makeLocks().locks, '/acme/settings/company?tab=members', fake.api)

    expect(fake.listMembers).toHaveBeenCalledWith('acme')
    expect(wrapper.get('[data-testid="member-user-2"]').text()).toContain('Morgan Member')
    expect(wrapper.get('[data-testid="member-user-2"]').text()).toContain('Accountant')

    await wrapper.get('[data-testid="edit-member-user-2"]').trigger('click')
    await wrapper.get('[data-testid="member-role-user-2"]').setValue('custom')
    await wrapper.get('[data-testid="member-section-user-2-reports"]').setValue(true)
    await wrapper.get('[data-testid="member-form-user-2"]').trigger('submit')
    await flushPromises()

    expect(fake.updateMember).toHaveBeenCalledWith(
      'acme',
      'user-2',
      { role: 'custom', sections: ['reports'] },
      { token: 'lease-token', version: 'lease-version' },
    )
    expect(wrapper.text()).toContain('Member access updated.')
  })

  it('removes a member after modal confirmation and dismisses member modals on Cancel and Escape', async () => {
    const fake = makeAdmin()
    const { wrapper } = await mountView(makeApi().api, makeLocks().locks, '/acme/settings/company?tab=members', fake.api)

    await wrapper.get('[data-testid="edit-member-user-2"]').trigger('click')
    expect(wrapper.find('[data-testid="member-form-user-2"]').exists()).toBe(true)
    await wrapper.get('[data-testid="member-edit-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="member-form-user-2"]').exists()).toBe(false)

    await wrapper.get('[data-testid="remove-member-user-2"]').trigger('click')
    expect(wrapper.find('[data-testid="remove-confirm-user-2"]').exists()).toBe(true)
    await wrapper.get('[data-testid="member-remove-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="remove-confirm-user-2"]').exists()).toBe(false)

    await wrapper.get('[data-testid="remove-member-user-2"]').trigger('click')
    await wrapper.get('dialog[open]').trigger('cancel')
    expect(wrapper.find('[data-testid="remove-confirm-user-2"]').exists()).toBe(false)

    await wrapper.get('[data-testid="remove-member-user-2"]').trigger('click')
    await wrapper.get('[data-testid="confirm-remove-user-2"]').trigger('click')
    await flushPromises()

    expect(fake.removeMember).toHaveBeenCalledWith(
      'acme',
      'user-2',
      { token: 'lease-token', version: 'lease-version' },
    )
    expect(wrapper.text()).toContain('Member removed.')
  })

  it('creates, resends and revokes invitations', async () => {
    const fake = makeAdmin()
    const { wrapper } = await mountView(makeApi().api, makeLocks().locks, '/acme/settings/company?tab=invitations', fake.api)

    await wrapper.get('[data-testid="invite-email"]').setValue('new@example.test')
    await wrapper.get('[data-testid="invite-role"]').setValue('custom')
    await wrapper.get('[data-testid="invite-section-reports"]').setValue(true)
    await wrapper.get('[data-testid="invitation-form"]').trigger('submit')
    await flushPromises()

    expect(fake.createInvitation).toHaveBeenCalledWith(
      'acme',
      { email: 'new@example.test', role: 'custom', sections: ['reports'] },
      { token: 'lease-token', version: 'lease-version' },
    )
    expect(wrapper.text()).toContain('Invitation sent.')

    await wrapper.get('[data-testid="resend-invitation-inv-1"]').trigger('click')
    await flushPromises()
    expect(fake.resendInvitation).toHaveBeenCalledWith('acme', 'inv-1', {
      token: 'lease-token',
      version: 'lease-version',
    })

    await wrapper.get('[data-testid="revoke-invitation-inv-1"]').trigger('click')
    await flushPromises()
    expect(fake.revokeInvitation).toHaveBeenCalledWith('acme', 'inv-1', {
      token: 'lease-token',
      version: 'lease-version',
    })
    expect(wrapper.text()).toContain('Invitation revoked.')
  })

  it('saves branding and refreshes the version', async () => {
    const fake = makeAdmin()
    const { wrapper } = await mountView(makeApi().api, makeLocks().locks, '/acme/settings/company?tab=branding', fake.api)

    expect(fake.getBranding).toHaveBeenCalledWith('acme')
    expect((wrapper.get('[data-testid="branding-initials"]').element as HTMLInputElement).value).toBe('CR')

    await wrapper.get('[data-testid="branding-name"]').setValue('Cedar Ridge Trading')
    await wrapper.get('[data-testid="branding-initials"]').setValue('ct')
    await wrapper.get('[data-testid="branding-text-color"]').setValue('#fefefe')
    await wrapper.get('[data-testid="branding-document-height"]').setValue('72')
    await wrapper.get('[data-testid="branding-form"]').trigger('submit')
    await flushPromises()

    expect(fake.updateBranding).toHaveBeenCalledWith(
      'acme',
      {
        brand_name: 'Cedar Ridge Trading',
        brand_initials: 'CT',
        brand_text_color: '#fefefe',
        brand_background_color: '#18181b',
        document_logo_max_height: 72,
        expected_updated: '2026-11-28 00:00:00.000Z',
      },
      { token: 'lease-token', version: 'lease-version' },
    )
    expect(wrapper.text()).toContain('Branding saved.')
    expect((wrapper.get('[data-testid="branding-preview"]').element as HTMLElement).style.backgroundColor).toBe(
      '#18181b',
    )
  })

  it('sends a settings read without a fresh step-up to the confirmation page with the same tab', async () => {
    const fake = makeApi()
    fake.getSettings.mockRejectedValueOnce(
      new CompanyApiError(403, 'Confirm your identity to continue.', { code: 'recent_auth_required' }),
    )
    const { router, wrapper } = await mountView(fake.api, makeLocks().locks, '/acme/settings/company?tab=members')
    expect(router.currentRoute.value.name).toBe('two-factor-reconfirm')
    expect(router.currentRoute.value.query.from).toBe('/acme/settings/company?tab=members')
    wrapper.unmount()
  })

  it('keeps unsaved input through an expired step-up and restores it on return', async () => {
    const first = makeApi()
    first.updateSettings.mockRejectedValueOnce(
      new CompanyApiError(403, 'Confirm your identity to continue.', { code: 'recent_auth_required' }),
    )
    const firstMount = await mountView(first.api, makeLocks().locks)
    await firstMount.wrapper.get('[data-testid="settings-name"]').setValue('Unsaved Holdings')
    await firstMount.wrapper.get('[data-testid="company-settings-form"]').trigger('submit')
    await flushPromises()
    expect(firstMount.router.currentRoute.value.name).toBe('two-factor-reconfirm')
    expect(firstMount.router.currentRoute.value.query.from).toBe('/acme/settings/company')
    firstMount.wrapper.unmount()

    const second = makeApi()
    const { wrapper } = await mountView(second.api, makeLocks().locks)
    expect((wrapper.get('[data-testid="settings-name"]').element as HTMLInputElement).value).toBe('Unsaved Holdings')
    expect(wrapper.text()).toContain('Your unsaved changes were restored')
  })

  it('does not restore input over settings that changed since', async () => {
    const first = makeApi()
    first.updateSettings.mockRejectedValueOnce(new CompanyApiError(403, 'Confirm.', { code: 'recent_auth_required' }))
    const firstMount = await mountView(first.api, makeLocks().locks)
    await firstMount.wrapper.get('[data-testid="settings-name"]').setValue('Stale Holdings')
    await firstMount.wrapper.get('[data-testid="company-settings-form"]').trigger('submit')
    await flushPromises()
    firstMount.wrapper.unmount()

    const second = makeApi()
    const stored = await second.api.getSettings('acme')
    second.getSettings.mockResolvedValueOnce({ ...stored, updated: 'changed-elsewhere' })
    const { wrapper } = await mountView(second.api, makeLocks().locks)
    expect((wrapper.get('[data-testid="settings-name"]').element as HTMLInputElement).value).not.toBe('Stale Holdings')
    expect(wrapper.text()).toContain('were not restored')
    expect(sessionStorage.getItem('lineledger:company-settings-draft:acme')).toBeNull()
  })

  it('keeps the branding tab draft through an expired step-up', async () => {
    const first = makeAdmin()
    first.updateBranding.mockRejectedValueOnce(
      new CompanyApiError(403, 'Confirm your identity to continue.', { code: 'recent_auth_required' }),
    )
    const firstMount = await mountView(
      makeApi().api,
      makeLocks().locks,
      '/acme/settings/company?tab=branding',
      first.api,
    )
    await firstMount.wrapper.get('[data-testid="branding-name"]').setValue('Draft Brand')
    await firstMount.wrapper.get('[data-testid="branding-form"]').trigger('submit')
    await flushPromises()
    expect(firstMount.router.currentRoute.value.name).toBe('two-factor-reconfirm')
    expect(firstMount.router.currentRoute.value.query.from).toBe('/acme/settings/company?tab=branding')
    firstMount.wrapper.unmount()

    const second = makeAdmin()
    const { wrapper, router } = await mountView(
      makeApi().api,
      makeLocks().locks,
      '/acme/settings/company?tab=branding',
      second.api,
    )
    expect(router.currentRoute.value.query.tab).toBe('branding')
    expect((wrapper.get('[data-testid="branding-name"]').element as HTMLInputElement).value).toBe('Draft Brand')
    expect(wrapper.text()).toContain('Your unsaved changes were restored')
  })
})
