// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import {
  AccountingApiError,
  todayDateString,
  type AccountSummary,
  type AccountingApi,
  type TrialBalanceReport,
} from '@/accounting/api'
import { en } from '@/i18n/en'
import TrialBalanceView from './TrialBalanceView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

const BALANCED: TrialBalanceReport = {
  as_of: '2026-02-28',
  accounts: [
    { id: 1, code: '1000', name: 'Cash', type: 'asset', debit_cents: 123456, credit_cents: 0 },
    { id: 2, code: '4000', name: 'Revenue', type: 'income', debit_cents: 0, credit_cents: 123456 },
  ],
  total_debit_cents: 123456,
  total_credit_cents: 123456,
}

function stubAccount(): AccountSummary {
  return {
    id: 1,
    parent_id: 0,
    code: '1000',
    name: 'Cash',
    type: 'asset',
    subtype: 'bank',
    normal_balance: 'debit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function makeFake(report: TrialBalanceReport = BALANCED) {
  const api: AccountingApi = {
    listAccounts: vi.fn(async () => ({ items: [], next_after: null })),
    listAllAccounts: vi.fn(async () => [stubAccount()]),
    createAccount: vi.fn(async () => stubAccount()),
    updateAccount: vi.fn(async () => stubAccount()),
    mergeAccount: vi.fn(async () => ({ survivor: stubAccount(), loser_id: 2, moved: {} })),
    listJournals: vi.fn(async () => ({ items: [], next_before: null })),
    getJournal: vi.fn(async () => ({
      id: 1,
      entry_no: 'JE-000001',
      date: '2026-01-01',
      memo: '',
      revision: 1,
      posted: false,
      voided: false,
      lines: [],
    })),
    createJournal: vi.fn(async () => ({
      entry_id: 1,
      entry_no: 'JE-000001',
      revision: 1,
      posted: false,
      reversal_id: 0,
      replayed: false,
    })),
    updateJournal: vi.fn(async () => ({
      entry_id: 1,
      entry_no: 'JE-000001',
      revision: 2,
      posted: false,
      reversal_id: 0,
      replayed: false,
    })),
    runJournalAction: vi.fn(async () => ({
      entry_id: 1,
      entry_no: 'JE-000001',
      revision: 2,
      posted: true,
      reversal_id: 0,
      replayed: false,
    })),
    getTrialBalance: vi.fn(async (_slug: string, _asOf: string, _mode) => ({
      ...report,
    })),
  }
  return { api }
}

async function mountView(api: AccountingApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/:company/reports/trial-balance',
        name: 'reports-trial-balance',
        component: TrialBalanceView,
      },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/reports/trial-balance')
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(TrialBalanceView, {
    props: { api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('TrialBalanceView', () => {
  it('defaults to today, loads the fiscal view, and shows exact totals with a balanced badge', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api)

    expect(fake.api.getTrialBalance).toHaveBeenCalledWith('acme', todayDateString(), 'fiscal')
    expect((wrapper.get('[data-testid="trial-date"]').element as HTMLInputElement).value).toBe(
      todayDateString(),
    )
    const table = wrapper.get('[data-testid="trial-table"]')
    expect(table.text()).toContain('Cash')
    expect(table.text()).toContain('Revenue')
    expect(table.text()).toContain('1,234.56')
    expect(wrapper.get('[data-testid="trial-totals"]').text()).toContain('1,234.56')
    expect(wrapper.get('[data-testid="trial-balance-status"]').text()).toBe('Balanced')
  })

  it('switches to the cumulative ledger view', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="mode-cumulative"]').trigger('click')
    await flushPromises()

    expect(fake.api.getTrialBalance).toHaveBeenLastCalledWith(
      'acme',
      todayDateString(),
      'cumulative',
    )
  })

  it('reloads the report for a chosen as_of date', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake.api)

    await wrapper.get('[data-testid="trial-date"]').setValue('2026-01-31')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.api.getTrialBalance).toHaveBeenLastCalledWith('acme', '2026-01-31', 'fiscal')
  })

  it('reports an out-of-balance result and hides zero rows', async () => {
    const fake = makeFake({
      ...BALANCED,
      accounts: [
        ...BALANCED.accounts,
        { id: 3, code: '9999', name: 'Zero account', type: 'asset', debit_cents: 0, credit_cents: 0 },
      ],
      total_credit_cents: 100000,
    })
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.get('[data-testid="trial-balance-status"]').text()).toBe('Out of balance')
    expect(wrapper.get('[data-testid="trial-table"]').text()).not.toContain('Zero account')
  })

  it('shows a server error instead of a stale report', async () => {
    const fake = makeFake()
    vi.mocked(fake.api.getTrialBalance).mockRejectedValueOnce(
      new AccountingApiError(400, 'Specify as_of as a valid YYYY-MM-DD date.'),
    )
    const { wrapper } = await mountView(fake.api)

    expect(wrapper.get('[role="alert"]').text()).toContain('Specify as_of as a valid YYYY-MM-DD date.')
    expect(wrapper.find('[data-testid="trial-table"]').exists()).toBe(false)
  })
})
