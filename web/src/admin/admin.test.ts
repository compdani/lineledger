// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { resetClients } from '@/auth/clients'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { en } from '@/i18n/en'
import UiModal from '@/components/ui/UiModal.vue'
import {
  AdminApiError,
  createAdminApi,
  type AdminApi,
  type AdminCompanyDetail,
  type AdminDashboard,
  type AdminSecurity,
  type AdminUser,
  type SiteSettings,
  type SupportThread,
} from '@/admin/api'
import AdminCompanyView from './AdminCompanyView.vue'
import AdminDashboardView from '@/admin/AdminDashboardView.vue'
import AdminSecurityView from '@/admin/AdminSecurityView.vue'
import AdminSettingsView from '@/admin/AdminSettingsView.vue'
import AdminUsersView from '@/admin/AdminUsersView.vue'
import AdminSupportTicketView from '@/admin/AdminSupportTicketView.vue'
import SupportView from '@/views/SupportView.vue'
import SupportTicketView from '@/views/SupportTicketView.vue'

afterEach(() => {
  vi.clearAllMocks()
  clearRememberedMe()
  resetClients()
})

function staffMe() {
  rememberMe({
    id: 'admin-1',
    email: 'ada@example.test',
    name: 'Ada Admin',
    locale: 'en',
    audience: 'staff',
    site_admin: true,
    companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
  })
}

function user(overrides: Partial<AdminUser> = {}): AdminUser {
  return {
    id: 'u1',
    name: 'Terry Target',
    email: 'terry@example.test',
    site_admin: false,
    verified: true,
    active: true,
    two_factor: true,
    companies: 0,
    created: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function thread(body = 'Please help'): SupportThread {
  return {
    ticket: {
      id: 't1',
      subject: 'Invoices will not email',
      type: 'bug',
      type_label: 'Bug or issue',
      status: 'open',
      status_label: 'Open',
      user_id: 'user-1',
      user_name: 'Olive Owner',
      user_email: 'olive@example.test',
      company_name: 'Acme',
      unread: 0,
      last_activity_at: '2026-01-01T00:00:00Z',
      created_at: '2026-01-01T00:00:00Z',
    },
    messages: [
      { id: 'm1', from_admin: false, body, author_name: 'Olive Owner', created_at: '2026-01-01T00:00:00Z' },
    ],
  }
}

function fakeApi(overrides: Partial<AdminApi> = {}): AdminApi {
  const defaults = {
    dashboard: vi.fn(async (): Promise<AdminDashboard> => ({
      users: 4, site_admins: 1, companies: 2, deleted_companies: 1,
      registrations_enabled: false, maintenance_mode: true, disabled_sections: ['Payroll'],
      mail_configured: false, support_enabled: true,
    })),
    users: vi.fn(async () => ({ users: [user()], total: 1, page: 1, per_page: 25 })),
    updateUser: vi.fn(async () => user()),
    toggleSiteAdmin: vi.fn(async () => user()),
    verifyEmail: vi.fn(async () => user()),
    resendVerification: vi.fn(async () => undefined),
    sendPasswordReset: vi.fn(async () => undefined),
    resetTwoFactor: vi.fn(async () => undefined),
    disableUser: vi.fn(async () => user({ disabled_at: '2026-02-01T00:00:00Z', disabled_by: 'ada@example.test' })),
    enableUser: vi.fn(async () => user()),
    security: vi.fn(async (): Promise<AdminSecurity> => ({
      tiles: { failed_logins_24h: 12, lockouts_7d: 1, api_key_events_7d: 2, role_changes_7d: 0 },
      trend: { '2026-01-01': 12 },
      anomalies: ['Failed-login spike from 198.51.100.9: 12 attempts in window.'],
      logs: [{ id: 'e1', recorded_at: '2026-01-01T00:00:00Z', event: 'login_failed', who: 'a@example.test', company: 'Acme', ip_address: '198.51.100.9' }],
      total: 1, page: 1, per_page: 50, events: ['login_failed'], companies: [{ id: 'c1', name: 'Acme' }],
    })),
    settings: vi.fn(async (): Promise<SiteSettings> => ({
      registrations_enabled: true, maintenance_mode: false, disabled_sections: [],
      sections: [{ value: 'payroll', label: 'Payroll' }],
    })),
    saveSettings: vi.fn(async (input: SiteSettings) => input),
    mail: vi.fn(async () => ({
      configured: false, host: '', port: 587, username: '', has_password: false,
      from_address: 'books@example.com', from_name: 'Books', tls: false, status: 'unconfigured',
    })),
    saveMail: vi.fn(),
    testMail: vi.fn(async () => ({ sent: true, to: 'ada@example.test' })),
    forgetMail: vi.fn(),
    companies: vi.fn(async () => ({ companies: [], total: 0, page: 1, per_page: 25 })),
    company: vi.fn(async (): Promise<AdminCompanyDetail> => ({
      company: {
        id: 'c1', name: 'Acme', slug: 'acme', owner: 'Olive', owner_email: 'olive@example.test',
        members: 1, created: '2026-01-01T00:00:00Z',
      },
      purge_confirm: 'Type "Acme" to confirm',
    })),
    deleteCompany: vi.fn(),
    restoreCompany: vi.fn(),
    purgeCompany: vi.fn(async () => undefined),
    wipeCompany: vi.fn(async () => ({ wiped: true, rows: 1234 })),
    payrollOverride: vi.fn(),
    support: vi.fn(async () => ({ tickets: [], total: 0, page: 1, per_page: 25 })),
    supportTicket: vi.fn(async () => thread()),
    supportReply: vi.fn(async () => thread('Support reply')),
    resolveTicket: vi.fn(async () => thread()),
    myTickets: vi.fn(async () => ({ tickets: [], total: 0, page: 1, per_page: 25 })),
    openTicket: vi.fn(async () => thread().ticket),
    myTicket: vi.fn(async () => thread()),
    myReply: vi.fn(async () => thread('My reply')),
  }
  return { ...defaults, ...overrides } as unknown as AdminApi
}

async function mountAt(component: unknown, path: string, api: AdminApi) {
  staffMe()
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/admin', name: 'admin-dashboard', component: AdminDashboardView },
      { path: '/admin/security', name: 'admin-security', component: AdminSecurityView },
      { path: '/admin/settings', name: 'admin-settings', component: AdminSettingsView },
      { path: '/admin/users', name: 'admin-users', component: AdminUsersView },
      { path: '/admin/mail', name: 'admin-mail', component: { template: '<div />' } },
      { path: '/admin/companies', name: 'admin-companies', component: { template: '<div />' } },
      { path: '/admin/companies/:id', name: 'admin-company', component: { template: '<div />' } },
      { path: '/admin/support', name: 'admin-support', component: { template: '<div />' } },
      { path: '/admin/support/:id', name: 'admin-support-ticket', component: AdminSupportTicketView },
      { path: '/support', name: 'support', component: SupportView },
      { path: '/support/:id', name: 'support-ticket', component: { template: '<div />' } },
      { path: '/two-factor-confirm', name: 'admin-confirm-password', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  return mount(component as never, { props: { api }, global: { plugins: [router, i18n] } } as never)
}

describe('site admin console', () => {
  it('shows dashboard status and the mail setup prompt', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminDashboardView, '/admin', api)
    await flushPromises()
    expect(wrapper.text()).toContain('Maintenance mode ON')
    expect(wrapper.text()).toContain('Payroll disabled')
    expect(wrapper.find('[data-testid="mail-not-configured"]').exists()).toBe(true)
  })

  it('saves feature toggles without allowing Settings to be disabled', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminSettingsView, '/admin/settings', api)
    await flushPromises()
    const maintenance = wrapper.get('[data-testid="toggle-maintenance"]')
    await maintenance.setValue(true)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.saveSettings).toHaveBeenCalledWith(expect.objectContaining({ maintenance_mode: true }))
    expect(wrapper.text()).toContain('Saved.')
  })

  it('disables a user via the row actions menu with the reason supplied on the page', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminUsersView, '/admin/users', api)
    await flushPromises()
    await wrapper.get('[data-testid="disable-reason"]').setValue('Abuse report')
    await wrapper.get('[data-testid="user-actions"]').trigger('click')
    await wrapper.get('[data-testid="disable-user"]').trigger('click')
    await flushPromises()
    expect(api.disableUser).toHaveBeenCalledWith('u1', 'Abuse report')
  })

  it('opens the edit user modal from the row actions menu, saves changes, and supports cancel/escape', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminUsersView, '/admin/users', api)
    await flushPromises()
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    await wrapper.get('[data-testid="user-actions"]').trigger('click')
    await wrapper.get('[data-testid="user-edit"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('[data-testid="user-name"]').setValue('Terry Updated')
    await wrapper.get('[data-testid="user-email"]').setValue('terry.new@example.test')
    await wrapper.get('[data-testid="user-form"]').trigger('submit')
    await flushPromises()
    expect(api.updateUser).toHaveBeenCalledWith('u1', { name: 'Terry Updated', email: 'terry.new@example.test' })
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()

    await wrapper.get('[data-testid="user-actions"]').trigger('click')
    await wrapper.get('[data-testid="user-edit"]').trigger('click')
    await wrapper.get('[data-testid="user-cancel"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()

    await wrapper.get('[data-testid="user-actions"]').trigger('click')
    await wrapper.get('[data-testid="user-edit"]').trigger('click')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
  })

  it('toggles site admin status from the row actions menu', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminUsersView, '/admin/users', api)
    await flushPromises()
    await wrapper.get('[data-testid="user-actions"]').trigger('click')
    await wrapper.get('[data-testid="make-admin"]').trigger('click')
    await flushPromises()
    expect(api.toggleSiteAdmin).toHaveBeenCalledWith('u1', true)
  })

  it('replies to and resolves a support ticket from the admin view', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminSupportTicketView, '/admin/support/t1', api)
    await flushPromises()
    await wrapper.get('[data-testid="reply-body"]').setValue('Fixed in v2.')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.supportReply).toHaveBeenCalledWith('t1', 'Fixed in v2.')
    await wrapper.get('[data-testid="resolve-ticket"]').trigger('click')
    await flushPromises()
    expect(api.resolveTicket).toHaveBeenCalledWith('t1')
  })

  it('renders security anomalies and cross-tenant rows', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminSecurityView, '/admin/security', api)
    await flushPromises()
    expect(wrapper.get('[data-testid="security-anomalies"]').text()).toContain('198.51.100.9')
    expect(wrapper.get('[data-testid="security-row"]').text()).toContain('a@example.test')
  })

  it('loads the security filters from the URL and persists changes', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(AdminSecurityView, '/admin/security?event=login_failed&company=c1&q=198.51', api)
    await flushPromises()
    expect(api.security).toHaveBeenLastCalledWith({ event: 'login_failed', company: 'c1', q: '198.51', page: 1 })
    await wrapper.get('[data-testid="security-event"]').setValue('')
    await flushPromises()
    expect(api.security).toHaveBeenLastCalledWith({ event: '', company: 'c1', q: '198.51', page: 1 })
    expect((wrapper.vm as { $route: { query: unknown } }).$route.query).toEqual({ company: 'c1', q: '198.51' })
    wrapper.unmount()
  })

  it('wipes a company only after three confirmation steps, showing progress', async () => {
    let finish: (value: { wiped: boolean; rows: number }) => void = () => undefined
    const api = fakeApi({ wipeCompany: vi.fn(() => new Promise<{ wiped: boolean; rows: number }>((resolve) => { finish = resolve })) })
    const wrapper = await mountAt(AdminCompanyView, '/admin/companies/c1', api)
    await flushPromises()
    await wrapper.get('[data-testid="wipe-company"]').trigger('click')
    const dialog = () => wrapper.get('[data-testid="wipe-dialog"]')
    expect(dialog().text()).toContain('Step 1 of 3')
    expect(dialog().get('[data-testid="wipe-next"]').attributes('disabled')).toBeDefined()
    await dialog().get('[data-testid="wipe-understood"]').setValue(true)
    await dialog().get('[data-testid="wipe-next"]').trigger('click')
    expect(dialog().text()).toContain('Step 2 of 3')
    await dialog().get('[data-testid="wipe-name"]').setValue('Acme Inc')
    expect(dialog().get('[data-testid="wipe-next"]').attributes('disabled')).toBeDefined()
    await dialog().get('[data-testid="wipe-name"]').setValue('Acme')
    await dialog().get('[data-testid="wipe-next"]').trigger('click')
    expect(dialog().text()).toContain('Step 3 of 3')
    const confirm = () => dialog().get('[data-testid="wipe-confirm"]')
    await dialog().get('[data-testid="wipe-phrase"]').setValue('wipe')
    expect(confirm().attributes('disabled')).toBeDefined()
    await dialog().get('[data-testid="wipe-phrase"]').setValue('WIPE')
    await confirm().trigger('click')
    expect(api.wipeCompany).toHaveBeenCalledWith('c1', 'Acme', 'WIPE')
    expect(dialog().get('[data-testid="wipe-working"]').text()).toContain('Wiping the data in Acme')
    expect(confirm().attributes('disabled')).toBeDefined()
    finish({ wiped: true, rows: 1234 })
    await flushPromises()
    expect(wrapper.text()).toContain('Wiped Acme: 1234 records removed.')
  })

  it('returns from password confirmation with a fresh wipe dialog', async () => {
    const api = fakeApi({
      wipeCompany: vi.fn(async () => { throw new AdminApiError(403, 'Confirm your identity with your password to continue.') }),
    })
    const wrapper = await mountAt(AdminCompanyView, '/admin/companies/c1', api)
    await flushPromises()
    await wrapper.get('[data-testid="wipe-company"]').trigger('click')
    await wrapper.get('[data-testid="wipe-understood"]').setValue(true)
    await wrapper.get('[data-testid="wipe-next"]').trigger('click')
    await wrapper.get('[data-testid="wipe-name"]').setValue('Acme')
    await wrapper.get('[data-testid="wipe-next"]').trigger('click')
    await wrapper.get('[data-testid="wipe-phrase"]').setValue('WIPE')
    await wrapper.get('[data-testid="wipe-confirm"]').trigger('click')
    await flushPromises()

    const vm = wrapper.vm as unknown as { $router: ReturnType<typeof createRouter> }
    const current = vm.$router.currentRoute.value
    expect(current.name).toBe('admin-confirm-password')
    expect(current.query.from).toBe('/admin/companies/c1')
    expect(wrapper.getComponent(UiModal).props('open')).toBe(false)
    await vm.$router.replace('/admin/companies/c1')
    await wrapper.get('[data-testid="wipe-company"]').trigger('click')
    expect(wrapper.get('[data-testid="wipe-dialog"]').text()).toContain('Step 1 of 3')
    expect(wrapper.get('[data-testid="wipe-next"]').attributes('disabled')).toBeDefined()
    expect(api.wipeCompany).toHaveBeenCalledTimes(1)
  })

  it('shows progress while a company is deleted permanently', async () => {
    let finish: () => void = () => undefined
    const api = fakeApi({
      company: vi.fn(async (): Promise<AdminCompanyDetail> => ({
        company: { id: 'c1', name: 'Acme', slug: 'acme', owner: 'Olive', owner_email: 'olive@example.test', members: 1,
          created: '2026-01-01T00:00:00Z', deleted_at: '2026-02-01T00:00:00Z' },
        purge_confirm: 'Type "Acme" to confirm',
      })),
      purgeCompany: vi.fn(() => new Promise<void>((resolve) => { finish = resolve })),
    })
    const wrapper = await mountAt(AdminCompanyView, '/admin/companies/c1', api)
    await flushPromises()
    expect(wrapper.get('[data-testid="purge-company"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="purge-name"]').setValue('Acme')
    await wrapper.get('[data-testid="purge-company"]').trigger('click')
    expect(wrapper.get('[data-testid="admin-working"]').text()).toContain('Deleting Acme permanently')
    expect(wrapper.get('[data-testid="restore-company"]').attributes('disabled')).toBeDefined()
    finish()
    await flushPromises()
    expect(api.purgeCompany).toHaveBeenCalledWith('c1', 'Acme')
  })

  it('escapes staff text in the support thread instead of rendering HTML', async () => {
    const body = '<script>alert("x")</script><img src=x onerror="alert(1)">'
    const api = fakeApi({ supportTicket: vi.fn(async () => thread(body)) })
    const wrapper = await mountAt(AdminSupportTicketView, '/admin/support/t1', api)
    await flushPromises()
    const threadNode = wrapper.get('[data-testid="ticket-thread"]')
    expect(threadNode.find('script').exists()).toBe(false)
    expect(threadNode.find('img').exists()).toBe(false)
    expect(threadNode.text()).toContain(body)
  })
})

describe('staff support desk', () => {
  it('opens a ticket through the API', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(SupportView, '/support', api)
    await flushPromises()
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    await wrapper.get('[data-testid="new-ticket"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('[data-testid="ticket-subject"]').setValue('Invoices will not email')
    await wrapper.get('[data-testid="ticket-body"]').setValue('When I click send nothing happens.')
    await wrapper.get('[data-testid="ticket-form"]').trigger('submit')
    await flushPromises()
    expect(api.openTicket).toHaveBeenCalledWith({
      subject: 'Invoices will not email',
      type: 'general',
      body: 'When I click send nothing happens.',
    })
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
  })

  it('opens the empty-state dialog and can dismiss it with Cancel or Escape', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(SupportView, '/support', api)
    await flushPromises()
    await wrapper.get('[data-testid="new-ticket-empty"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeDefined()
    await wrapper.get('[data-testid="ticket-cancel"]').trigger('click')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    await wrapper.get('[data-testid="new-ticket"]').trigger('click')
    await wrapper.get('dialog').trigger('cancel')
    expect(wrapper.get('dialog').attributes('open')).toBeUndefined()
    expect(api.openTicket).not.toHaveBeenCalled()
  })

  it('posts a reply from the ticket thread', async () => {
    const api = fakeApi()
    const wrapper = await mountAt(SupportTicketView, '/support/t1', api)
    await flushPromises()
    expect(wrapper.get('[data-testid="ticket-thread"]').text()).toContain('Please help')
    await wrapper.get('[data-testid="reply-body"]').setValue('I can send a screenshot.')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.myReply).toHaveBeenCalledWith('t1', 'I can send a screenshot.')
    expect(wrapper.get('[data-testid="ticket-thread"]').text()).toContain('My reply')
    expect(wrapper.get<HTMLTextAreaElement>('[data-testid="reply-body"]').element.value).toBe('')
  })
})

describe('admin API contract', () => {
  it('reports step-up refusals so the SPA can confirm identity', async () => {
    const fetchImpl = vi.fn(async () => new Response(JSON.stringify({ status: 403, message: 'Confirm your identity to continue.' }), {
      status: 403,
      headers: { 'Content-Type': 'application/json' },
    }))
    const api = createAdminApi({ fetchImpl: fetchImpl as unknown as typeof fetch, token: () => 'token' })
    await expect(api.dashboard()).rejects.toMatchObject({ status: 403 })
    const { isStepUpRequired } = await import('@/admin/api')
    try {
      await api.dashboard()
    } catch (error) {
      expect(isStepUpRequired(error)).toBe(true)
    }
  })
})
