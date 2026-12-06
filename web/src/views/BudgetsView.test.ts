// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import type { BudgetRecord, BudgetsApi } from '@/budgets/api'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import BudgetsView from './BudgetsView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.clearAllMocks()
})

function account(id: number, code: string, name: string, type = 'income', active = true): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype: type,
    normal_balance: type === 'income' ? 'credit' : 'debit',
    description: '',
    active,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function months(...values: number[]): number[] {
  const result = new Array(12).fill(0)
  values.forEach((value, index) => {
    result[index] = value
  })
  return result
}

function budget(overrides: Partial<BudgetRecord> = {}): BudgetRecord {
  return {
    id: 7,
    record_id: 'rec-7',
    name: 'FY2026 plan',
    fiscal_year: 2026,
    class_id: 0,
    location_id: 0,
    notes: '',
    lines_count: 1,
    lines: [{ account: 1, months: months(100000, 50000) }],
    ...overrides,
  }
}

function makeFake(initial: BudgetRecord[] = [budget()]) {
  let rows = initial.map((item) => ({ ...item }))
  const list = vi.fn(async () => rows.map((item) => ({ ...item })))
  const get = vi.fn(async (_slug: string, id: number) => {
    const found = rows.find((item) => item.id === id)
    if (!found) {
      throw new Error('missing budget')
    }
    return { ...found }
  })
  const create = vi.fn(async (_slug: string, payload: unknown) => {
    const next = budget({ id: 20, record_id: 'rec-20', ...(payload as Partial<BudgetRecord>) })
    rows = [...rows, next]
    return next
  })
  const update = vi.fn(async (_slug: string, id: number, payload: unknown) => {
    const next = budget({ id, ...(payload as Partial<BudgetRecord>) })
    rows = rows.map((item) => (item.id === id ? next : item))
    return next
  })
  const remove = vi.fn(async (_slug: string, id: number) => {
    rows = rows.filter((item) => item.id !== id)
  })
  const duplicate = vi.fn(async (_slug: string, id: number) => {
    const source = rows.find((item) => item.id === id)
    const next = budget({ id: 21, record_id: 'rec-21', name: `${source?.name} (copy)` })
    rows = [...rows, next]
    return next
  })
  const seed = vi.fn(async () => [{ account: 1, months: months(0, 60000) }])
  // A July fiscal year in February: Laravel defaults the new budget to FY2025
  // and labels the columns Jul…Jun.
  const options = vi.fn(async () => ({
    fiscal_year_start_month: 7,
    today: '2026-02-15',
    default_fiscal_year: 2025,
  }))
  const api: BudgetsApi = { list, get, options, create, update, remove, duplicate, seed }
  return { api, list, get, options, create, update, remove, duplicate, seed }
}

function makeLocks() {
  const acquire = vi.fn(async () => ({
    acquired: true,
    enabled: true,
    token: 't'.repeat(40),
    version: 'v'.repeat(20),
    noun: 'budget',
  }))
  const release = vi.fn(async () => {})
  const heartbeat = vi.fn(async () => ({ status: 'held' }))
  const locks: EditLocksApi = { acquire, release, heartbeat } as unknown as EditLocksApi
  return { locks, acquire, release, heartbeat }
}

async function mountView(
  fake: ReturnType<typeof makeFake>,
  options: { path?: string; locks?: EditLocksApi } = {},
) {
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
      { path: '/:company/budgets', name: 'budgets', component: BudgetsView },
      { path: '/:company/budgets/create', name: 'budgets-create', component: BudgetsView },
      { path: '/:company/budgets/:budget/edit', name: 'budgets-edit', component: BudgetsView },
      { path: '/:company/reports/:report', name: 'report-viewer', component: { template: '<div />' } },
    ],
  })
  await router.push(options.path ?? '/acme/budgets')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en } })
  const wrapper = mount(BudgetsView, {
    props: {
      api: fake.api,
      locks: options.locks,
      accounts: { listAllAccounts: async () => [account(1, '4000', 'Sales'), account(2, '6000', 'Rent', 'expense'), account(3, '1000', 'Bank', 'asset')] },
      references: {
        get: async <T>(_slug: string, kind: string) =>
          ({
            kind,
            items:
              kind === 'classifications'
                ? [{ id: 1, record_id: 'cls-1', name: 'Dept A', is_active: true }]
                : [{ id: 1, record_id: 'loc-1', name: 'Head office', is_active: true }],
          }) as unknown as T,
      },
    },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('BudgetsView', () => {
  it('lists budgets with scope, line count and the report link', async () => {
    const fake = makeFake([budget({ class_id: 1 })])
    const { wrapper } = await mountView(fake)

    expect(fake.list).toHaveBeenCalledWith('acme')
    const rows = wrapper.findAll('[data-testid="budget-row-list"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]?.text()).toContain('FY2026 plan')
    expect(rows[0]?.text()).toContain('Dept A')
    expect(rows[0]?.text()).toContain('1')
    const link = rows[0]?.findAll('a').find((item) => item.text() === 'Budget vs. Actual')
    expect(link?.attributes('href')).toContain('/acme/reports/budget-vs-actual')
    expect(link?.attributes('href')).toContain('budget=7')
  })

  it('anchors the month grid and the default year to the company fiscal year', async () => {
    const fake = makeFake([])
    const { wrapper } = await mountView(fake, { path: '/acme/budgets/create' })

    expect(fake.options).toHaveBeenCalledWith('acme')
    const year = wrapper.get('[data-testid="budget-fiscal-year"]').element as HTMLInputElement
    expect(year.value).toBe('2025')
    const headers = wrapper.findAll('thead th').map((cell) => cell.text())
    expect(headers.slice(1, 13)).toEqual(['Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec', 'Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun'])

    // The first column is the fiscal start month, so month_1 keeps meaning July.
    await wrapper.get('[data-testid="budget-name"]').setValue('FY2025 plan')
    await wrapper.get('[data-testid="budget-row-account"]').setValue('1')
    await wrapper.findAll('[data-testid="budget-month"]')[0]!.setValue('1000.00')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    const payload = fake.create.mock.calls[0]?.[1] as { fiscal_year: number; lines: Array<{ months: number[] }> }
    expect(payload.fiscal_year).toBe(2025)
    expect(payload.lines[0]?.months[0]).toBe(100000)
  })

  it('creates a budget from prior-year actuals', async () => {
    const fake = makeFake([])
    const { wrapper, router } = await mountView(fake, { path: '/acme/budgets/create' })

    await wrapper.get('[data-testid="budget-name"]').setValue('FY2026 plan')
    await wrapper.get('[data-testid="budget-fiscal-year"]').setValue(2026)
    await wrapper.get('[data-testid="budget-seed-mode"]').setValue('actuals')
    await wrapper.get('[data-testid="budget-apply-seed"]').trigger('click')
    await flushPromises()

    expect(fake.seed).toHaveBeenCalledWith('acme', { fiscalYear: 2026, classId: null, locationId: null })
    const rows = wrapper.findAll('[data-testid="budget-row"]')
    expect(rows).toHaveLength(1)
    expect((rows[0]?.get('[data-testid="budget-row-account"]').element as HTMLSelectElement).value).toBe('1')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledTimes(1)
    const payload = fake.create.mock.calls[0]?.[1] as { name: string; lines: Array<{ account: number; months: number[] }> }
    expect(payload.name).toBe('FY2026 plan')
    expect(payload.lines).toEqual([{ account: 1, months: months(0, 60000) }])
    expect(router.currentRoute.value.name).toBe('budgets')
  })

  it('edits with the staff lease and sends its token and version', async () => {
    const fake = makeFake()
    const { locks, acquire } = makeLocks()
    const { wrapper } = await mountView(fake, { path: '/acme/budgets/7/edit', locks })

    expect(fake.get).toHaveBeenCalledWith('acme', 7)
    expect(acquire).toHaveBeenCalledWith('acme', 'budgets', 'rec-7', false)
    await wrapper.get('[data-testid="budget-name"]').setValue('Renamed plan')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledTimes(1)
    const [slug, id, payload, lease] = fake.update.mock.calls[0] as unknown as [
      string,
      number,
      { name: string },
      { token: string; version: string },
    ]
    expect(slug).toBe('acme')
    expect(id).toBe(7)
    expect(payload.name).toBe('Renamed plan')
    expect(lease).toEqual({ token: 't'.repeat(40), version: 'v'.repeat(20) })
  })

  it('duplicates and deletes from the list', async () => {
    const fake = makeFake([budget(), budget({ id: 8, record_id: 'rec-8', name: 'Second plan' })])
    const { wrapper } = await mountView(fake)

    await wrapper.findAll('[data-testid="budget-duplicate"]')[0]?.trigger('click')
    await flushPromises()
    expect(fake.duplicate).toHaveBeenCalledWith('acme', 7)
    expect(wrapper.findAll('[data-testid="budget-row-list"]')).toHaveLength(3)
    expect(wrapper.text()).toContain('Budget duplicated.')

    window.confirm = vi.fn(() => true)
    await wrapper.findAll('[data-testid="budget-delete"]')[0]?.trigger('click')
    await flushPromises()
    expect(fake.remove).toHaveBeenCalledWith('acme', 7, undefined)
    expect(wrapper.text()).toContain('Budget deleted.')
  })

  it('refuses duplicate accounts and invalid money before saving', async () => {
    const fake = makeFake([])
    const { wrapper } = await mountView(fake, { path: '/acme/budgets/create' })
    await wrapper.get('[data-testid="budget-name"]').setValue('Plan')

    await wrapper.get('[data-testid="budget-add-row"]').trigger('click')
    const accountSelects = wrapper.findAll('[data-testid="budget-row-account"]')
    const selects = accountSelects.map((item) => item.element as HTMLSelectElement)
    selects[0]!.value = '1'
    selects[0]!.dispatchEvent(new Event('change'))
    selects[1]!.value = '1'
    selects[1]!.dispatchEvent(new Event('change'))
    await flushPromises()
    await wrapper.get('form').trigger('submit')
    expect(wrapper.text()).toContain('Each account can only appear once.')
    expect(fake.create).not.toHaveBeenCalled()

    selects[1]!.value = '2'
    selects[1]!.dispatchEvent(new Event('change'))
    const amount = wrapper.findAll('[data-testid="budget-month"]')[0]!
    await amount.setValue('abc')
    await wrapper.get('form').trigger('submit')
    expect(wrapper.text()).toContain('Enter a valid monthly amount.')
    expect(fake.create).not.toHaveBeenCalled()
  })
})
