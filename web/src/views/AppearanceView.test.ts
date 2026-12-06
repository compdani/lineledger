// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import type { Appearance, SettingsApi } from '@/settings/api'
import AppearanceView from './AppearanceView.vue'

afterEach(() => {
  localStorage.clear()
  delete document.documentElement.dataset.theme
  vi.clearAllMocks()
})

function makeApi(initial: Appearance = { calculator_mode: 'standard', escape_goes_back: true }) {
  let current = initial
  const getAppearance = vi.fn(async () => current)
  const saveAppearance = vi.fn(async (input: Partial<Appearance>) => {
    current = {
      calculator_mode: input.calculator_mode ?? current.calculator_mode,
      escape_goes_back: input.escape_goes_back ?? current.escape_goes_back,
    }
    return current
  })
  const api: SettingsApi = {
    getAppearance,
    saveAppearance,
    getNavigation: vi.fn(),
    saveNavigation: vi.fn(),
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
  return { api, getAppearance, saveAppearance, current: () => current }
}

async function mountView(api: SettingsApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/settings/appearance', name: 'appearance-settings', component: AppearanceView },
      { path: '/settings/profile', name: 'profile', component: { template: '<div />' } },
    ],
  })
  await router.push('/settings/appearance')
  await router.isReady()
  return mount(AppearanceView, {
    props: { api },
    global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
      stubs: { AppShell: { template: '<main><slot /></main>' }, SettingsNav: { template: '<nav />' } },
    },
  })
}

describe('AppearanceView', () => {
  it('loads the saved calculator mode and escape preference', async () => {
    const fake = makeApi({ calculator_mode: 'adding_machine', escape_goes_back: false })
    const wrapper = await mountView(fake.api)
    await flushPromises()
    expect((wrapper.get('[data-testid="calculator-adding"]').element as HTMLInputElement).checked).toBe(true)
    expect((wrapper.get('[data-testid="escape-goes-back"]').element as HTMLInputElement).checked).toBe(false)
  })

  it('saves a calculator change and reloads it from the server', async () => {
    const fake = makeApi()
    const first = await mountView(fake.api)
    await flushPromises()
    await first.get('[data-testid="calculator-adding"]').trigger('change')
    await flushPromises()
    expect(fake.saveAppearance).toHaveBeenCalledWith({ calculator_mode: 'adding_machine' })
    expect(fake.current().calculator_mode).toBe('adding_machine')

    const second = await mountView(fake.api)
    await flushPromises()
    expect((second.get('[data-testid="calculator-adding"]').element as HTMLInputElement).checked).toBe(true)
  })

  it('keeps the theme in this browser and applies it immediately', async () => {
    const fake = makeApi()
    const wrapper = await mountView(fake.api)
    await flushPromises()
    await wrapper.get('[data-testid="theme-dark"]').trigger('click')
    expect(localStorage.getItem('lineledger.theme')).toBe('dark')
    expect(document.documentElement.dataset.theme).toBe('dark')

    const second = await mountView(fake.api)
    await flushPromises()
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(second.get('[data-testid="theme-dark"]').classes()).toContain('border-primary')
  })
})
