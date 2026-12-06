// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createAudienceClients, resetClients, useClients } from '@/auth/clients'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { companyApi } from '@/companies/api'
import { MemoryStorage } from '@/auth/session-store'
import { authRecord, tokenWithExp } from '@/auth/testing'
import { en } from '@/i18n/en'
import type { Navigation, SearchResponse, WorkspaceApi } from '@/workspace/api'
import type { Appearance, SettingsApi } from '@/settings/api'
import { navigationUpdatedEvent } from '@/workspace/api'
import AppShell from './AppShell.vue'

const mountedShells: Array<{ unmount(): void }> = []

afterEach(() => {
  for (const wrapper of mountedShells.splice(0)) wrapper.unmount()
  vi.useRealTimers()
  vi.restoreAllMocks()
  clearRememberedMe()
  localStorage.clear()
  document.body.innerHTML = ''
  resetClients()
})

const NAV: Navigation = {
  groups: [
    {
      key: 'banking',
      label: 'Banking',
      items: [{ key: 'banking.register', label: 'Bank register', path: '/acme/banking/register' }],
    },
    {
      key: 'customers',
      label: 'Sales',
      items: [
        { key: 'sales.invoices', label: 'Invoices', path: '/acme/sales/invoices' },
        { key: 'sales.reminders', label: 'Payment reminders', path: '/acme/reminders' },
      ],
    },
  ],
}

const SEARCH: SearchResponse = {
  query: 'needle',
  groups: [
    {
      key: 'invoices',
      label: 'Invoices',
      results: [
        { type: 'invoice', label: 'NEEDLE-1', secondary: 'Acme', meta: 'posted', amount_cents: 120000, amount_display: '1,200.00', path: '/acme/sales/invoices' },
      ],
    },
  ],
}

function makeFake(nav: Navigation = NAV) {
  const navigation = vi.fn(async () => nav)
  const search = vi.fn(async () => SEARCH)
  const api = {
    dashboard: vi.fn(),
    updateOnboarding: vi.fn(),
    dismissImportBanner: vi.fn(),
    navigation,
    search,
  } as unknown as WorkspaceApi
  return { api, navigation, search }
}

function shellSettings(appearance: Appearance = { calculator_mode: 'standard', escape_goes_back: true }): SettingsApi {
  return {
    getAppearance: vi.fn(async () => appearance),
    saveAppearance: vi.fn(),
    getNavigation: vi.fn(),
    saveNavigation: vi.fn(),
    getLegal: vi.fn(async () => []),
    getSecurity: vi.fn(),
    changePassword: vi.fn(),
    listSessions: vi.fn(async () => []),
    revokeSession: vi.fn(),
    getProfile: vi.fn(),
    saveProfile: vi.fn(),
    deleteProfile: vi.fn(),
    twoFactorStatus: vi.fn(),
    confirmTwoFactor: vi.fn(),
  } as unknown as SettingsApi
}

async function mountShell(fake: ReturnType<typeof makeFake>, appearance?: Appearance, siteAdmin = true) {
  const clients = createAudienceClients('http://127.0.0.1:8090', new MemoryStorage())
  clients.staff.authStore.save(tokenWithExp(60), authRecord())
  useClients(clients)
  rememberMe({
    id: 'user-1', email: 'ada@example.test', name: 'Ada King Lovelace',
    locale: 'en', audience: 'staff', site_admin: siteAdmin, current_company: 'acme',
    companies: [
      { id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' },
      { id: 'c2', slug: 'other', name: 'Other Co', role: 'viewer' },
    ],
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/login', name: 'staff-login', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
      { path: '/:company/reminders', name: 'reminders', component: { template: '<div />' } },
      { path: '/:company/sales/invoices', name: 'sales-invoices', component: { template: '<div />' } },
      { path: '/:company/banking/register', name: 'banking-register', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/dashboard')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(AppShell, {
    attachTo: document.body,
    props: { workspaceApi: fake.api, settings: shellSettings(appearance) },
    global: { plugins: [router, i18n] },
    slots: { default: '<p>Body</p>' },
  })
  await flushPromises()
  mountedShells.push(wrapper)
  return { wrapper, router, clients }
}

describe('AppShell navigation and search', () => {
  it('renders only the navigation groups returned for the member', async () => {
    const fake = makeFake()
    const { wrapper } = await mountShell(fake)

    expect(fake.navigation).toHaveBeenCalledWith('acme')
    const nav = wrapper.get('[data-testid="workspace-navigation"]').text()
    expect(nav).toContain('Banking')
    expect(nav).toContain('Bank register')
    expect(nav).toContain('Payment reminders')
    expect(nav).not.toContain('Purchases')
  })

  it('hides the navigation when no groups are accessible', async () => {
    const fake = makeFake({ groups: [] })
    const { wrapper } = await mountShell(fake)

    expect(wrapper.find('[data-testid="workspace-navigation"]').exists()).toBe(false)
  })

  it('searches after a short debounce and renders grouped links', async () => {
    vi.useFakeTimers()
    const fake = makeFake()
    const { wrapper } = await mountShell(fake)

    await wrapper.get('[data-testid="global-search-trigger"]').trigger('click')
    await wrapper.get('[data-testid="global-search-input"]').setValue('needle')
    vi.advanceTimersByTime(300)
    await flushPromises()

    expect(fake.search).toHaveBeenCalledWith('acme', 'needle')
    const results = wrapper.get('[data-testid="global-search-results"]').text()
    expect(results).toContain('Invoices')
    expect(results).toContain('NEEDLE-1')
    expect(results).toContain('1,200.00')
    expect(results).toContain('Acme')
    expect(wrapper.get('[data-testid="global-search-result"]').attributes('href')).toBe('/acme/sales/invoices')
  })

  it('does not search for fewer than two characters', async () => {
    vi.useFakeTimers()
    const fake = makeFake()
    const { wrapper } = await mountShell(fake)

    await wrapper.get('[data-testid="global-search-trigger"]').trigger('click')
    await wrapper.get('[data-testid="global-search-input"]').setValue('n')
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(fake.search).not.toHaveBeenCalled()
  })
  it('opens the sidebar calculator and honours the adding-machine total', async () => {
    const fake = makeFake()
    const { wrapper } = await mountShell(fake, { calculator_mode: 'adding_machine', escape_goes_back: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="calculator-dialog"]').exists()).toBe(false)
    await wrapper.get('[data-testid="calculator-trigger"]').trigger('click')
    expect(wrapper.get('[data-testid="calculator-dialog"]').text()).toContain('Calculator')
    expect(wrapper.find('[data-testid="calculator-total"]').exists()).toBe(true)
    const button = (label: string) => wrapper.get('[data-testid="calculator-dialog"]').findAll('button').find((node) => node.text() === label)!
    await button('7').trigger('click')
    await button('+').trigger('click')
    await wrapper.get('[data-testid="calculator-total"]').trigger('click')
    expect(wrapper.get('[data-testid="calculator-display"]').text()).toBe('7.00')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.find('[data-testid="calculator-dialog"]').exists()).toBe(false)
  })

  it('closes, opens and remembers sidebar groups and marks the active page', async () => {
    const { wrapper, router } = await mountShell(makeFake())
    const selector = '[data-sidebar-group="banking"] button'
    expect(wrapper.get(selector).attributes('aria-expanded')).toBe('true')
    await wrapper.get(selector).trigger('click')
    expect(wrapper.get(selector).attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('#sidebar-group-banking').isVisible()).toBe(false)
    const restored = await mountShell(makeFake())
    expect(restored.wrapper.get(selector).attributes('aria-expanded')).toBe('false')
    await wrapper.get(selector).trigger('click')
    await router.push('/acme/banking/register')
    await flushPromises()
    expect(wrapper.get('#sidebar-group-banking a').attributes('aria-current')).toBe('page')
    expect(wrapper.get('#sidebar-group-customers a').attributes('aria-current')).toBeUndefined()
  })

  it('opens the keyboard palette and follows the selected result', async () => {
    vi.useFakeTimers()
    const { wrapper, router } = await mountShell(makeFake())
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', metaKey: true }))
    await flushPromises()
    const input = wrapper.get('[data-testid="global-search-input"]')
    expect(input.element.closest('dialog')?.open).toBe(true)
    expect(document.activeElement).toBe(input.element)
    await input.setValue('needle')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    await input.trigger('keydown', { key: 'ArrowDown' })
    expect(wrapper.get('[data-testid="global-search-result"]').attributes('aria-selected')).toBe('true')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/acme/sales/invoices')
    expect(input.element.closest('dialog')?.open).toBe(false)
  })

  it('lists memberships, sends a different company to the switch API and reports failure', async () => {
    const switchCompany = vi.spyOn(companyApi, 'switchCompany').mockRejectedValueOnce(new Error('unavailable'))
    const { wrapper } = await mountShell(makeFake())
    await wrapper.get('[data-testid="company-switcher-trigger"]').trigger('click')
    const [current, other] = wrapper.findAll('[data-testid="company-switcher-item"]')
    expect(current?.attributes('aria-current')).toBe('true')
    await current?.trigger('click')
    expect(switchCompany).not.toHaveBeenCalled()
    expect(other?.text()).toBe('Other Co')
    await other?.trigger('click')
    await flushPromises()
    expect(switchCompany).toHaveBeenCalledExactlyOnceWith('other', 'acme')
    expect(wrapper.get('[role="alert"]').text()).toContain('Could not switch companies')
  })

  it('renders account actions with the unread count and clears the staff session on log out', async () => {
    const { wrapper, router, clients } = await mountShell(makeFake({ ...NAV, support_unread: 2 }))
    await wrapper.get('[data-testid="sidebar-menu-button"]').trigger('click')
    expect(wrapper.get('[data-testid="support-link"]').text()).toContain('2')
    expect(wrapper.get('[data-testid="admin-link"]').attributes('href')).toBe('/admin')
    expect(wrapper.text()).toContain('ada@example.test')
    await wrapper.get('[data-testid="logout-button"]').trigger('click')
    await flushPromises()
    expect(clients.staff.authStore.token).toBe('')
    expect(router.currentRoute.value.name).toBe('staff-login')
  })

  it('keeps site administration and closed support out of the account menu', async () => {
    const { wrapper } = await mountShell(makeFake({ ...NAV, support_enabled: false }), undefined, false)
    await wrapper.get('[data-testid="sidebar-menu-button"]').trigger('click')
    expect(wrapper.find('[data-testid="support-link"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-link"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="logout-button"]').exists()).toBe(true)
  })

  it('accepts calculator keyboard input and places the result in the last field', async () => {
    const { wrapper } = await mountShell(makeFake())
    const input = document.createElement('input')
    input.value = 'unmodified'
    document.body.append(input)
    input.focus()
    const entered = vi.fn()
    input.addEventListener('input', entered)
    await wrapper.get('[data-testid="calculator-trigger"]').trigger('click')
    const calculator = wrapper.get('[data-testid="calculator-dialog"]')
    for (const key of ['8', '*', '3', 'Enter']) await calculator.trigger('keydown', { key })
    expect(wrapper.get('[data-testid="calculator-display"]').text()).toBe('24.00')
    await calculator.trigger('keydown', { key: 'Enter', metaKey: true })
    await flushPromises()
    expect(input.value).toBe('24.00')
    expect(entered).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="calculator-dialog"]').exists()).toBe(false)
  })

  it('opens the mobile drawer, makes the page inert and closes with Escape', async () => {
    const { wrapper, router } = await mountShell(makeFake())
    const trigger = wrapper.get('[data-testid="sidebar-toggle"]')
    await trigger.trigger('click')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('#staff-sidebar').attributes('aria-modal')).toBe('true')
    expect(trigger.element.closest('[inert]')).not.toBeNull()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(trigger.attributes('aria-expanded')).toBe('false')
    expect(router.currentRoute.value.path).toBe('/acme/dashboard')
  })

  it('Escape asks before leaving a changed form', async () => {
    const fake = makeFake()
    const { router } = await mountShell(fake, { calculator_mode: 'standard', escape_goes_back: true })
    await flushPromises()
    await router.push('/acme/reminders')
    await flushPromises()
    const form = document.createElement('form')
    const input = document.createElement('input')
    form.appendChild(input)
    document.body.appendChild(form)
    document.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    input.dispatchEvent(new Event('input', { bubbles: true }))
    const previousConfirm = window.confirm
    const confirm = vi.fn(() => false)
    window.confirm = confirm
    const back = vi.spyOn(router, 'back')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await new Promise((resolve) => setTimeout(resolve, 25))
    expect(confirm).toHaveBeenCalledWith(
      "Leave this page? Changes you haven't saved will be lost.",
    )
    expect(back).not.toHaveBeenCalled()
    form.remove()
    window.confirm = previousConfirm
  })

  it('Escape goes back when the preference is on', async () => {
    const fake = makeFake()
    const { router } = await mountShell(fake, { calculator_mode: 'standard', escape_goes_back: true })
    await flushPromises()
    await router.push('/acme/reminders')
    await flushPromises()
    const back = vi.spyOn(router, 'back')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await new Promise((resolve) => setTimeout(resolve, 25))
    expect(back).toHaveBeenCalled()
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/acme/dashboard')
  })

  it('reveals hidden links for this browser only, and puts them back', async () => {
    const fake = makeFake({ ...NAV, has_hidden: true })
    const { wrapper } = await mountShell(fake)
    const toggle = () => wrapper.get('[data-testid="sidebar-show-all"]')
    expect(toggle().text()).toBe('Show all sections')
    await toggle().trigger('click')
    await flushPromises()
    expect(fake.navigation).toHaveBeenLastCalledWith('acme', true)
    expect(toggle().text()).toBe('Show fewer')
    expect(localStorage.getItem('lineledger.sidebar-show-all')).toBe('1')
    const again = makeFake({ ...NAV, has_hidden: true })
    await mountShell(again)
    expect(again.navigation).toHaveBeenLastCalledWith('acme', true)
    await toggle().trigger('click')
    await flushPromises()
    expect(fake.navigation).toHaveBeenLastCalledWith('acme')
    const plain = await mountShell(makeFake())
    expect(plain.wrapper.find('[data-testid="sidebar-show-all"]').exists()).toBe(false)
  })

  it('names the company of the address, not the one opened last', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountShell(fake)
    await router.push('/other/dashboard')
    await flushPromises()
    expect(fake.navigation).toHaveBeenLastCalledWith('other')
    await wrapper.get('[data-testid="company-switcher-trigger"]').trigger('click')
    const current = wrapper.findAll('[data-testid="company-switcher-item"]').filter((item) => item.attributes('aria-current') === 'true')
    expect(current.map((item) => item.text())).toEqual(['Other Co'])
  })
})

describe('AppShell state', () => {
  const item = (key: string, path: string) => ({ key, label: key, path })
  const navOf = (...items: ReturnType<typeof item>[]): Navigation => ({ groups: [{ key: 'banking', label: 'Banking', items }] })
  const deferred = <T>() => {
    let resolve!: (value: T) => void
    const promise = new Promise<T>((done) => { resolve = done })
    return { promise, resolve }
  }
  const openSearch = async (wrapper: Awaited<ReturnType<typeof mountShell>>['wrapper'], term: string) => {
    await wrapper.get('[data-testid="global-search-trigger"]').trigger('click')
    await wrapper.get('[data-testid="global-search-input"]').setValue(term)
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
  }

  it('marks only the closest menu entry, for its own pages and filters', async () => {
    const { wrapper, router } = await mountShell(makeFake(navOf(
      item('banking.register', '/acme/banking/register'), item('bills', '/acme/purchases'), item('orders', '/acme/purchases/orders'),
      item('overdue', '/acme/reminders?show=overdue'),
    )))
    router.addRoute({ path: '/:company/:rest(.*)*', component: { template: '<div />' } })
    for (const [path, want] of [
      ['/acme/purchases/orders/7', ['orders']], ['/acme/purchases/5', ['bills']], ['/acme/banking/rules', ['banking.register']],
      ['/acme/reminders', []], ['/acme/reminders?show=overdue', ['overdue']], ['/acme/purchases-old', []],
    ] as const) {
      await router.push(path)
      await flushPromises()
      const active = wrapper.findAll('#sidebar-group-banking [aria-current="page"]').map((link) => link.text())
      expect(active, path).toEqual([...want])
    }
  })

  it('shows at most two initials', async () => {
    const { wrapper } = await mountShell(makeFake())
    expect(wrapper.get('[data-testid="sidebar-menu-button"]').text()).toMatch(/^AK\s*Ada/)
  })

  it('opens the company it switched to', async () => {
    vi.spyOn(companyApi, 'switchCompany').mockResolvedValueOnce({ next: '/other/dashboard' } as never)
    const assign = vi.spyOn(window.location, 'assign').mockImplementation(() => undefined)
    const { wrapper } = await mountShell(makeFake())
    await wrapper.get('[data-testid="company-switcher-trigger"]').trigger('click')
    await wrapper.findAll('[data-testid="company-switcher-item"]')[1]!.trigger('click')
    await flushPromises()
    expect(assign).toHaveBeenCalledExactlyOnceWith('/other/dashboard')
  })

  it('ignores a menu that arrives after the company changed', async () => {
    const fake = makeFake()
    const slow = deferred<Navigation>()
    fake.navigation.mockReturnValueOnce(slow.promise).mockResolvedValueOnce(navOf(item('second', '/other/banking/register')))
    const { wrapper, router } = await mountShell(fake)
    await router.push('/other/dashboard')
    await flushPromises()
    slow.resolve(navOf(item('first', '/acme/banking/register')))
    await flushPromises()
    expect(wrapper.get('[data-testid="workspace-navigation"]').text()).toContain('second')
  })

  it('ignores search results for an earlier term', async () => {
    vi.useFakeTimers()
    const fake = makeFake()
    const slow = deferred<SearchResponse>()
    fake.search.mockReturnValueOnce(slow.promise).mockResolvedValueOnce({ query: 'second', groups: [] })
    const { wrapper } = await mountShell(fake)
    await openSearch(wrapper, 'first')
    await wrapper.get('[data-testid="global-search-input"]').setValue('second')
    await vi.advanceTimersByTimeAsync(300)
    slow.resolve(SEARCH)
    await flushPromises()
    expect(wrapper.get('[data-testid="global-search-results"]').text()).not.toContain('NEEDLE-1')
  })

  it('wraps around the results and starts empty next time', async () => {
    vi.useFakeTimers()
    const fake = makeFake()
    const row = SEARCH.groups[0]!.results[0]!
    fake.search.mockResolvedValueOnce({ query: 'needle', groups: [{ key: 'invoices', label: 'Invoices', results: [row, { ...row, label: 'NEEDLE-2' }] }] })
    const { wrapper } = await mountShell(fake)
    await openSearch(wrapper, 'needle')
    const input = wrapper.get<HTMLInputElement>('[data-testid="global-search-input"]')
    const selected = () => wrapper.findAll('[data-testid="global-search-result"]').map((hit) => hit.attributes('aria-selected'))
    for (const [key, want] of [['ArrowUp', ['false', 'true']], ['ArrowDown', ['true', 'false']], ['ArrowUp', ['false', 'true']]] as const) {
      await input.trigger('keydown', { key })
      expect(selected()).toEqual([...want])
    }
    await wrapper.get('[data-testid="global-search-result"]').trigger('click')
    expect(input.element.value).toBe('')
  })

  it('reloads the menu when its settings change', async () => {
    const fake = makeFake()
    await mountShell(fake)
    window.dispatchEvent(new Event(navigationUpdatedEvent))
    await flushPromises()
    expect(fake.navigation).toHaveBeenCalledTimes(2)
  })

  it('closes an open menu on a click elsewhere and on leaving the page', async () => {
    const { wrapper, router } = await mountShell(makeFake())
    const trigger = wrapper.get('[data-testid="company-switcher-trigger"]')
    await trigger.trigger('click')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    document.body.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(trigger.attributes('aria-expanded')).toBe('false')
    await trigger.trigger('click')
    await router.push('/acme/reminders')
    await flushPromises()
    expect(trigger.attributes('aria-expanded')).toBe('false')
  })
})
