// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { en } from '@/i18n/en'
import CompanyPickerView from './CompanyPickerView.vue'

afterEach(() => {
  clearRememberedMe()
})

async function mountView() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/companies', name: 'companies', component: CompanyPickerView },
      { path: '/companies/new', name: 'companies-new', component: { template: '<div />' } },
      { path: '/companies/restore', name: 'companies-restore', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
      { path: '/settings/profile', name: 'profile', component: { template: '<div />' } },
    ],
  })
  await router.push('/companies')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(CompanyPickerView, { global: { plugins: [router, i18n] } })
  await flushPromises()
  return { wrapper, router }
}

describe('CompanyPickerView', () => {
  it('offers company creation from the picker', async () => {
    rememberMe({
      id: 'user-1',
      email: 'owner@example.test',
      name: 'Owner',
      locale: 'en',
      audience: 'staff',
      companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
    })
    const { wrapper, router } = await mountView()
    const routes = {
      'picker-company': '/acme/dashboard',
      'picker-new-company': '/companies/new',
      'picker-restore-backup': '/companies/restore',
      'picker-account-settings': '/settings/profile',
    }
    for (const [control, path] of Object.entries(routes)) {
      await router.push('/companies')
      await wrapper.get(`[data-testid="${control}"]`).trigger('click')
      await flushPromises()
      expect(router.currentRoute.value.path).toBe(path)
    }
  })
})
