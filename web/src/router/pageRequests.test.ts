// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter, type RouteRecordRaw } from 'vue-router'
import { en } from '@/i18n/en'
import { routes } from './routes'

const prefix = '/api/lineledger/companies/acme'

/**
 * Opens every company page with the real API clients and lists what it reads.
 * internal/web/postingtest/page_requests_test.go replays the list as a member
 * with only the page's section. After a deliberate change, run
 * vitest with -u to rewrite it.
 */
it('lists the requests of every company page', async () => {
  vi.useFakeTimers({ now: new Date('2026-05-04T12:00:00'), toFake: ['Date'] })
  const pages: Record<string, string[]> = {}
  const stub = { template: '<i />' }
  for (const route of routes) {
    if (!route.component || !route.path.startsWith('/:company')) continue
    const requests = new Set<string>()
    vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
      const url = new URL(String(input), 'http://test.local')
      if ((init?.method ?? 'GET') === 'GET' && url.pathname.startsWith(prefix)) {
        requests.add(url.pathname.slice(prefix.length) + url.search)
      }
      return Response.json({ id: 1, record_id: 'record', document_type: 'invoice', contact_id: 1, status: 'draft', items: [], features: {}, meta: {} })
    }))
    const component = typeof route.component === 'function'
      ? (await (route.component as () => Promise<{ default: object }>)()).default : route.component
    const all = routes.map((row) => row === route ? { ...row, component } : row.component ? { path: row.path, name: row.name, component: stub } : row)
    const router = createRouter({ history: createMemoryHistory(), routes: all as RouteRecordRaw[] })
    const path = route.path.replace(':company', 'acme').replace(/:[A-Za-z]+(\([^)]*\))?[?*+]?/g, '1')
    await router.push(path)
    const wrapper = mount({ template: '<router-view />' }, { global: {
      plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })],
      stubs: { AppShell: { template: '<main><slot /></main>' } },
      config: { errorHandler: () => undefined, warnHandler: () => undefined },
    } })
    for (let i = 0; i < 8; i++) await flushPromises()
    if (route.name === 'settings-lists') {
      await router.push(`${path}?tab=payment-terms`)
      for (let i = 0; i < 8; i++) await flushPromises()
    }
    wrapper.unmount()
    pages[String(route.name)] = [...requests].sort()
  }
  vi.useRealTimers()
  vi.unstubAllGlobals()
  await expect(JSON.stringify(pages, null, 1) + '\n').toMatchFileSnapshot('./pageRequests.json')
}, 120_000)
