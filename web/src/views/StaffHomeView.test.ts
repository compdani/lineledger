// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { resetClients } from '@/auth/clients'
import { en } from '@/i18n/en'
import type { TodayInsight } from '@/insights/api'
import type { Dashboard, WorkspaceApi } from '@/workspace/api'
import StaffHomeView from './StaffHomeView.vue'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  clearRememberedMe()
  resetClients()
  globalThis.localStorage.clear()
})

const FULL: Dashboard = {
  as_of: '2026-11-28',
  currency_code: 'USD',
  sections: { banking: true, customers: true, vendors: true, reports: true },
  quickbooks_import: { id: 'run-1', current_step: 3, status: 'in_progress' },
  cash_flow: [{ label: 'Nov', inflow_cents: 100000, outflow_cents: 35000 }],
  cash: {
    cents: 24891000,
    change_pct: 4.2,
    accounts: [
      { id: 1, code: '1010', name: 'Checking', subtype: 'Bank', balance_cents: 20000000, active: true },
    ],
  },
  accounts_receivable: { cents: 1200000, count: 3, overdue_cents: 25000 },
  accounts_payable: { cents: 800000, overdue_cents: 0, due_this_week: 2 },
  profit: {
    mtd_income_cents: 500000,
    mtd_expense_cents: 300000,
    mtd_net_cents: 200000,
    mtd_change_pct: -1.5,
    ytd_income_cents: 6000000,
    ytd_expense_cents: 4000000,
    ytd_net_cents: 2000000,
    ytd_start: '2026-01-01',
  },
  onboarding: {
    completed: [], dismissed: false, enabled: true,
    tips: [
      { key: 'customize-sidebar', title: 'Customize your sidebar', body: 'Organize your links.' },
      { key: 'bank-register', title: 'Bank register', body: 'Manage bank transactions.' },
    ],
  },
  recent: [
    { kind: 'invoice', id: 9, label: 'Invoice INV-1 — Acme', date: '2026-11-27', cents: 120000, direction: 'in', url: '/acme/sales/invoices' },
  ],
  shortcuts: [
    { key: 'invoice', label: 'New invoice', path: '/acme/sales/invoices' },
    { key: 'bill', label: 'New bill', path: '/acme/purchases/bills' },
  ],
}

function makeFake(dashboard: Dashboard = FULL) {
  const getDashboard = vi.fn(async () => dashboard)
  const dismiss = vi.fn(async () => undefined)
  const api = {
    dashboard: getDashboard,
    updateOnboarding: vi.fn(async (_slug: string, action: { tip: string }) => ({
      ...dashboard.onboarding, completed: [action.tip],
    })),
    dismissImportBanner: dismiss,
    navigation: vi.fn(),
    search: vi.fn(),
  } as unknown as WorkspaceApi
  const today = vi.fn(async (): Promise<TodayInsight> => ({ insight: null, enabled: true }))
  const insights = { today, history: vi.fn(), setShowOnDashboard: vi.fn(), setAINarration: vi.fn() }
  return { api, getDashboard, dismiss, insights, today }
}

const INSIGHT = {
  id: 'insight-1',
  date: '2026-11-29',
  type: 'cash-trend-30d',
  source: 'template' as const,
  headline: 'Cash is up 12% over the last 30 days',
  body: 'Nice work.',
  cta: { route: '/acme/reports/cash-flow', label: 'View cash flow' },
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/dashboard') {
  rememberMe({
    id: 'user-1',
    email: 'ada@example.test',
    name: 'Ada',
    locale: 'en',
    audience: 'staff',
    companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/dashboard', name: 'staff-home', component: StaffHomeView },
      { path: '/:company/import-from-quickbooks', name: 'quickbooks-import', component: { template: '<div />' } },
      { path: '/:company/insights', name: 'insights', component: { template: '<div />' } },
      { path: '/:company/reports/:report', name: 'report', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(StaffHomeView, {
    props: { api: fake.api, insights: fake.insights as never },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('StaffHomeView dashboard', () => {
  it('shows whole-dollar KPI tiles, exact chart figures and the recent transaction', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.getDashboard).toHaveBeenCalledWith('acme')
    expect(wrapper.get('[data-testid="dashboard-cash"] p.tabular-nums').text()).toBe('$248,910')
    expect(wrapper.get('[data-testid="dashboard-receivable"] p.tabular-nums').text()).toBe('$12,000')
    expect(wrapper.get('[data-testid="dashboard-receivable"]').text()).toContain('3 open invoices')
    expect(wrapper.get('[data-testid="dashboard-payable"] p.tabular-nums').text()).toBe('$8,000')
    expect(wrapper.get('[data-testid="dashboard-profit"] p.tabular-nums').text()).toBe('$2,000')
    expect(wrapper.get('[data-testid="dashboard-profit"]').text()).toContain('1.5%')
    expect(wrapper.get('[data-testid="dashboard-cash-flow"] tbody').text()).toContain('Nov$1,000.00$350.00')
    expect(wrapper.get('[data-testid="dashboard-profit-summary"] tbody').text()).toContain('Income$60,000.00')
    expect(wrapper.get('[data-testid="dashboard-position"] tbody').text()).toContain('Payable$8,000.00')
    expect(wrapper.get('[data-testid="dashboard-recent"]').text()).toContain('Invoice INV-1')
  })

  it('pages through tips and saves the selected tip as done', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    const tips = wrapper.get('[data-testid="onboarding-tips"]')
    expect(tips.text()).toContain('1 of 2')
    await tips.get('button[aria-label="Next"]').trigger('click')
    expect(tips.text()).toContain('Bank register')
    expect(tips.text()).toContain('2 of 2')
    const checkbox = tips.get<HTMLInputElement>('[data-testid="onboarding-check"]')
    await checkbox.setValue(true)
    await flushPromises()
    expect(fake.api.updateOnboarding).toHaveBeenCalledExactlyOnceWith('acme', { tip: 'bank-register', completed: true })
    expect(checkbox.element.checked).toBe(true)
    await tips.get('button[aria-label="Previous"]').trigger('click')
    expect(checkbox.element.checked).toBe(false)
  })

  it('omits widgets the member cannot access', async () => {
    const fake = makeFake({
      ...FULL,
      quickbooks_import: undefined,
      sections: { ...FULL.sections, banking: false, vendors: false, reports: false },
      cash: undefined,
      cash_flow: undefined,
      accounts_payable: undefined,
      profit: undefined,
      shortcuts: [{ key: 'invoice', label: 'New invoice', path: '/acme/sales/invoices' }],
    })
    const { wrapper } = await mountView(fake)

    expect(wrapper.find('[data-testid="dashboard-cash"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="dashboard-payable"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="dashboard-profit"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="dashboard-cash-flow"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="dashboard-profit-summary"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="dashboard-position"] tbody').text()).not.toContain('Payable')
    expect(wrapper.find('[data-testid="dashboard-receivable"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="dashboard-import-banner"]').exists()).toBe(false)
  })

  it('confirms a finished QuickBooks import only when the wizard sent the user here', async () => {
    const plain = await mountView(makeFake())
    expect(plain.wrapper.find('[data-testid="dashboard-import-done"]').exists()).toBe(false)

    const done = await mountView(makeFake(), '/acme/dashboard?quickbooks=imported')
    expect(done.wrapper.get('[data-testid="dashboard-import-done"]').text()).toContain('Your QuickBooks import is complete')
  })

  it('shows and dismisses the QuickBooks resume banner', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(wrapper.get('[data-testid="dashboard-import-banner"]').text()).toContain('Finish setting up your company')
    vi.stubGlobal('confirm', vi.fn(() => true))
    await wrapper.get('[data-testid="dashboard-dismiss-import"]').trigger('click')
    await flushPromises()

    expect(fake.dismiss).toHaveBeenCalledWith('acme')
    expect(wrapper.find('[data-testid="dashboard-import-banner"]').exists()).toBe(false)
  })

  it('shows the daily insight card, its CTA and the history link', async () => {
    const fake = makeFake()
    fake.today.mockResolvedValueOnce({ insight: INSIGHT, enabled: true })
    const { wrapper } = await mountView(fake)

    expect(fake.today).toHaveBeenCalledWith('acme')
    expect(wrapper.get('[data-testid="daily-insight-card"]').text()).toContain(INSIGHT.headline)
    expect(wrapper.get('[data-testid="daily-insight-cta"]').attributes('href')).toBe('/acme/reports/cash-flow')
    expect(wrapper.get('[data-testid="daily-insight-history"]').attributes('href')).toBe('/acme/insights')
    expect(wrapper.find('[data-testid="daily-insight-ai-badge"]').exists()).toBe(false)
  })

  it('shows the AI badge and survives a per-day dismissal in local storage', async () => {
    globalThis.localStorage.setItem('insight-dismissed-c1-2026-11-29', '1')
    const fake = makeFake()
    fake.today.mockResolvedValueOnce({
      insight: { ...INSIGHT, source: 'ai' as const },
      enabled: true,
    })
    const { wrapper } = await mountView(fake)
    expect(wrapper.find('[data-testid="daily-insight-card"]').exists()).toBe(false)

    globalThis.localStorage.removeItem('insight-dismissed-c1-2026-11-29')
    const second = makeFake()
    second.today.mockResolvedValueOnce({ insight: { ...INSIGHT, source: 'ai' as const }, enabled: true })
    const { wrapper: shown } = await mountView(second)
    expect(shown.find('[data-testid="daily-insight-ai-badge"]').exists()).toBe(true)
    await shown.get('[data-testid="daily-insight-dismiss"]').trigger('click')
    expect(globalThis.localStorage.getItem('insight-dismissed-c1-2026-11-29')).toBe('1')
    expect(shown.find('[data-testid="daily-insight-card"]').exists()).toBe(false)
  })

  it('hides the card when the user turned the dashboard preference off', async () => {
    const fake = makeFake()
    fake.today.mockResolvedValueOnce({ insight: INSIGHT, enabled: false })
    const { wrapper } = await mountView(fake)

    expect(wrapper.find('[data-testid="daily-insight-card"]').exists()).toBe(false)
  })

  it('keeps the dashboard when the insight card request fails', async () => {
    const fake = makeFake()
    fake.today.mockRejectedValueOnce(new Error('insights unavailable'))
    const { wrapper } = await mountView(fake)

    expect(wrapper.find('[data-testid="daily-insight-card"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="dashboard-cash"]').text()).toContain('$248,910')
  })
})

describe('StaffHomeView figures and links', () => {
  const tile = (wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'], key: string) => wrapper.get(`[data-testid="dashboard-${key}"]`)

  it('links tiles to reports, or to the pages of a member without them', async () => {
    for (const [reports, want] of [
      [true, ['/acme/reports/cash-on-hand', '/acme/reports/open-invoices', '/acme/reports/ap-aging']],
      [false, ['/acme/banking/register', '/acme/sales/invoices', '/acme/purchases/bills']],
    ] as const) {
      const { wrapper } = await mountView(makeFake({ ...FULL, sections: { ...FULL.sections, reports } }))
      expect(['cash', 'receivable', 'payable'].map((key) => tile(wrapper, key).attributes('href'))).toEqual([...want])
      wrapper.unmount()
    }
  })

  it('shows changes without a sign and warns about bills due', async () => {
    const { wrapper } = await mountView(makeFake())
    expect(tile(wrapper, 'cash').text()).toContain('4.2%')
    expect(tile(wrapper, 'profit').text()).not.toContain('-1.5')
    expect(tile(wrapper, 'payable').find('.text-red-600').text()).toContain('2')
    const calm = await mountView(makeFake({ ...FULL, accounts_payable: { cents: 800000, overdue_cents: 0, due_this_week: 0 } }))
    expect(tile(calm.wrapper, 'payable').find('.text-red-600').exists()).toBe(false)
  })

  it('uses the company currency', async () => {
    const { wrapper } = await mountView(makeFake({ ...FULL, currency_code: 'EUR' }))
    expect(tile(wrapper, 'cash').text()).toContain('€248,910')
  })

  it('leaves out charts that have nothing to show', async () => {
    const zero = { ...FULL.profit!, ytd_income_cents: 0, ytd_expense_cents: 0 }
    const empty = await mountView(makeFake({ ...FULL, cash: { ...FULL.cash!, cents: 0 },
      accounts_receivable: { ...FULL.accounts_receivable!, cents: 0 }, accounts_payable: { ...FULL.accounts_payable!, cents: 0 }, profit: zero }))
    expect(empty.wrapper.find('[data-testid="dashboard-position"]').exists()).toBe(false)
    expect(empty.wrapper.find('[data-testid="dashboard-profit-summary"]').exists()).toBe(false)
    const income = await mountView(makeFake({ ...FULL, profit: { ...zero, ytd_income_cents: 100 } }))
    expect(income.wrapper.find('[data-testid="dashboard-profit-summary"]').exists()).toBe(true)
  })

  it('keeps the import reminder when the question is declined', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    vi.stubGlobal('confirm', vi.fn(() => false))
    await wrapper.get('[data-testid="dashboard-dismiss-import"]').trigger('click')
    await flushPromises()
    expect(fake.dismiss).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="dashboard-import-banner"]').exists()).toBe(true)
  })

  it('never shows one company in another', async () => {
    const fake = makeFake()
    let slowDashboard!: (value: Dashboard) => void
    let slowInsight!: (value: TodayInsight) => void
    let slowDismiss!: () => void
    fake.getDashboard.mockReturnValueOnce(new Promise((done) => { slowDashboard = done }))
    fake.today.mockReturnValueOnce(new Promise((done) => { slowInsight = done }))
    const { wrapper, router } = await mountView(fake)
    fake.getDashboard.mockResolvedValue({ ...FULL, cash: { ...FULL.cash!, cents: 500 } })
    await router.push('/other/dashboard')
    await flushPromises()
    expect(fake.getDashboard).toHaveBeenLastCalledWith('other')
    slowDashboard(FULL)
    slowInsight({ insight: INSIGHT, enabled: true })
    await flushPromises()
    expect(tile(wrapper, 'cash').text()).toContain('$5')
    expect(wrapper.find('[data-testid="daily-insight-card"]').exists()).toBe(false)

    fake.dismiss.mockReturnValueOnce(new Promise<undefined>((done) => { slowDismiss = () => done(undefined) }))
    vi.stubGlobal('confirm', vi.fn(() => true))
    await wrapper.get('[data-testid="dashboard-dismiss-import"]').trigger('click')
    await router.push('/acme/dashboard')
    await flushPromises()
    slowDismiss()
    await flushPromises()
    expect(wrapper.find('[data-testid="dashboard-import-banner"]').exists()).toBe(true)
  })
})
