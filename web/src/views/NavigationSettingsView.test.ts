// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { NavigationSettings, SettingsApi } from '@/settings/api'
import NavigationSettingsView from './NavigationSettingsView.vue'

const base: NavigationSettings = {
  company: { id: 'co-1', name: 'Cedar Ridge Books', slug: 'cedar-ridge-books' },
  groups: [
    {
      key: 'banking',
      label: 'Banking',
      items: [
        { key: 'banking.register', label: 'Bank register', path: '/cedar-ridge-books/banking/register' },
        { key: 'banking.transfers', label: 'Transfers', path: '/cedar-ridge-books/transfers' },
      ],
    },
  ],
  hidden: [],
}

function makeApi(initial: NavigationSettings = base) {
  let current = initial
  const getNavigation = vi.fn(async () => current)
  const saveNavigation = vi.fn(async (hidden: string[], reset = false) => {
    current = {
      ...current,
      hidden: reset ? [] : hidden,
    }
    return current
  })
  const api: SettingsApi = {
    getAppearance: vi.fn(),
    saveAppearance: vi.fn(),
    getNavigation,
    saveNavigation,
    getLegal: vi.fn(),
    getSecurity: vi.fn(),
    changePassword: vi.fn(),
    listSessions: vi.fn(async () => []),
    revokeSession: vi.fn(),
    getProfile: vi.fn(),
    saveProfile: vi.fn(),
    deleteProfile: vi.fn(),
    twoFactorStatus: vi.fn(),
    confirmTwoFactor: vi.fn(),
  }
  return { api, saveNavigation }
}

async function mountView(api: SettingsApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/settings/navigation', name: 'navigation-settings', component: NavigationSettingsView },
      { path: '/settings/profile', name: 'profile', component: { template: '<div />' } },
    ],
  })
  await router.push('/settings/navigation')
  await router.isReady()
  return mount(NavigationSettingsView, {
    props: { api },
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
      stubs: { AppShell: { template: '<main><slot /></main>' }, SettingsNav: { template: '<nav />' } },
    },
  })
}

describe('NavigationSettingsView', () => {
  it('saves unchecked links and groups', async () => {
    const fake = makeApi()
    const wrapper = await mountView(fake.api)
    await flushPromises()

    await wrapper.get('[data-testid="navigation-group-banking"]').setValue(false)
    expect(wrapper.get<HTMLInputElement>('[data-testid="navigation-item-banking-transfers"]').element.checked).toBe(true)
    await wrapper.get('[data-testid="navigation-form"]').trigger('submit')
    await flushPromises()

    expect(fake.saveNavigation).toHaveBeenCalledWith(['banking'], false, 'co-1')
  })

  it('loads saved hidden keys and resets them', async () => {
    const fake = makeApi({ ...base, hidden: ['banking.transfers'] })
    const wrapper = await mountView(fake.api)
    await flushPromises()
    expect((wrapper.get('[data-testid="navigation-item-banking-transfers"]').element as HTMLInputElement).checked).toBe(false)

    await wrapper.get('[data-testid="navigation-reset"]').trigger('click')
    await flushPromises()
    expect(fake.saveNavigation).toHaveBeenCalledWith([], true, 'co-1')
    expect((wrapper.get('[data-testid="navigation-item-banking-transfers"]').element as HTMLInputElement).checked).toBe(true)
  })

  it('shows the no-company notice', async () => {
    const fake = makeApi({ company: null, groups: [], hidden: [] })
    const wrapper = await mountView(fake.api)
    await flushPromises()
    expect(wrapper.get('[data-testid="navigation-no-company"]').text()).toContain('Select a company')
  })
})
