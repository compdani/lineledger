// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import HomeRedirectView from './HomeRedirectView.vue'

afterEach(() => {
  clearRememberedMe()
})

async function mountHome() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', name: 'home', component: HomeRedirectView },
      { path: '/companies', name: 'companies', component: { template: '<div />' } },
      { path: '/welcome', name: 'welcome', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
      { path: '/login', name: 'staff-login', component: { template: '<div />' } },
    ],
  })
  await router.push('/')
  await router.isReady()
  mount(HomeRedirectView, { global: { plugins: [router] } })
  await flushPromises()
  return router
}

describe('HomeRedirectView', () => {
  it('sends a single-company member to that company dashboard', async () => {
    rememberMe({
      id: 'u1',
      email: 'a@example.test',
      name: 'A',
      locale: 'en',
      audience: 'staff',
      companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
    })

    const router = await mountHome()
    expect(router.currentRoute.value.fullPath).toBe('/acme/dashboard')
  })

  it('sends a member with no company to company creation like Laravel', async () => {
    rememberMe({
      id: 'u1',
      email: 'a@example.test',
      name: 'A',
      locale: 'en',
      audience: 'staff',
      companies: [],
    })

    const router = await mountHome()
    expect(router.currentRoute.value.fullPath).toBe('/welcome')
  })

  it('sends a multi-company member to the company picker', async () => {
    rememberMe({
      id: 'u1',
      email: 'a@example.test',
      name: 'A',
      locale: 'en',
      audience: 'staff',
      companies: [
        { id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' },
        { id: 'c2', slug: 'beta', name: 'Beta', role: 'admin' },
      ],
    })

    const router = await mountHome()
    expect(router.currentRoute.value.fullPath).toBe('/companies')
  })
})
