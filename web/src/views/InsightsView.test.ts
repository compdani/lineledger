// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { resetClients } from '@/auth/clients'
import { en } from '@/i18n/en'
import type { InsightHistory, InsightsApi } from '@/insights/api'
import InsightsView from './InsightsView.vue'

afterEach(() => {
  vi.clearAllMocks()
  clearRememberedMe()
  resetClients()
  localStorage.clear()
})

function history(): InsightHistory {
  return {
    insights: [
      {
        id: 'ins-2', date: '2026-11-28', type: 'recurring-template-paused', source: 'template',
        headline: 'A recurring template is paused', body: 'Something stopped it from generating on schedule.',
        facts: { paused_count: 1 }, category: 'hygiene', category_label: 'Heads-up',
        cta: { route: '/acme/recurring', label: 'Review recurring' },
      },
      {
        id: 'ins-1', date: '2026-11-27', type: 'cash-trend-30d', source: 'ai',
        headline: 'Cash is up 12% over the last 30 days', body: 'Your bank balances total $48,200.',
        facts: { current_display: '$48,200' }, category: 'fact', category_label: 'Did you know', cta: null,
      },
    ],
    total: 2, page: 1, per_page: 30, has_more: false, show_on_dashboard: true,
    ai_narration: false, ai_narration_available: true,
    dismiss_keys: ['insight-dismissed-c1-2026-11-28', 'insight-dismissed-c1-2026-11-27'],
    health: {
      period: {
        revenue_cents: { cents: 125000, display: '$1,250' },
        net_income_cents: { cents: 50000, display: '$500' },
        cash_cents: { cents: 48200, display: '$482' },
        current_assets_cents: { cents: 90000, display: '$900' },
        current_liabilities_cents: { cents: 30000, display: '$300' },
      },
      ratios: {
        gross_margin: { value: 0.4, display: '40.0%' },
        net_margin: { value: 0.2, display: '20.0%' },
        current_ratio: { value: 3, display: '3.00' },
        cash_runway_months: { value: 4.5, display: '4.5' },
        dso_days: { value: 21, display: '21 days' },
      },
      has_data: true,
    },
  }
}

function makeFake() {
  let showOnDashboard = true
  const historyFn = vi.fn(async () => ({ ...history(), show_on_dashboard: showOnDashboard }))
  const today = vi.fn(async () => ({ insight: null, enabled: showOnDashboard }))
  const setAINarration = vi.fn(async (_slug: string, enabled: boolean) => ({ ai_narration: enabled }))
  const setShowOnDashboard = vi.fn(async (_slug: string, show: boolean) => {
    showOnDashboard = show
    return { show_on_dashboard: show }
  })
  const api = { history: historyFn, today, setShowOnDashboard, setAINarration } as unknown as InsightsApi
  return { api, historyFn, setShowOnDashboard, setAINarration }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  rememberMe({
    id: 'user-1', email: 'ada@example.test', name: 'Ada', locale: 'en', audience: 'staff',
    companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/insights', name: 'insights', component: InsightsView },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/insights')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InsightsView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('InsightsView', () => {
  it('renders history rows, categories, AI marker and the health panel', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.historyFn).toHaveBeenCalledWith('acme', 1)
    const text = wrapper.get('[data-testid="insights-history"]').text()
    expect(text).toContain('A recurring template is paused')
    expect(text).toContain('Heads-up')
    expect(text).toContain('Cash is up 12% over the last 30 days')
    expect(text).toContain('Written with AI')
    expect(text).toContain('Review recurring')
    const health = wrapper.get('[data-testid="insights-health"]').text()
    expect(health).toContain('$1,250')
    expect(health).toContain('40.0%')
    expect(health).toContain('21 days')
  })

  it('saves the dashboard preference through the API', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const toggle = wrapper.get('[data-testid="insights-dashboard-switch"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(true)

    await toggle.trigger('change')
    await flushPromises()

    expect(fake.setShowOnDashboard).toHaveBeenCalledWith('acme', false)
    expect(wrapper.text()).toContain('Show daily insights on my dashboard')
  })

  it('saves the per-company AI narration switch', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const toggle = wrapper.get('[data-testid="insights-ai-switch"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(false)

    await toggle.trigger('change')
    await flushPromises()

    expect(fake.setAINarration).toHaveBeenCalledWith('acme', true)
    expect((wrapper.get('[data-testid="insights-ai-switch"]').element as HTMLInputElement).checked).toBe(true)
  })

  it('clears both dismissal keys before navigating back to the dashboard', async () => {
    const fake = makeFake()
    localStorage.setItem('insight-dismissed-c1-2026-11-28', '1')
    localStorage.setItem('insight-dismissed-c1-2026-11-27', '1')
    const { wrapper, router } = await mountView(fake)

    await wrapper.get('[data-testid="insights-show-again"]').trigger('click')
    await flushPromises()

    expect(localStorage.getItem('insight-dismissed-c1-2026-11-28')).toBeNull()
    expect(localStorage.getItem('insight-dismissed-c1-2026-11-27')).toBeNull()
    expect(router.currentRoute.value.path).toBe('/acme/dashboard')
  })
})
