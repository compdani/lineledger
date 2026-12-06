// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString } from '@/accounting/api'
import { en } from '@/i18n/en'
import type { BalanceSheetReport, ProfitAndLossReport, ReportsApi } from '@/reports/api'
import FinancialStatementsView from './FinancialStatementsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

const PNL: ProfitAndLossReport = {
  from: '2026-01-01',
  to: '2026-03-31',
  income: [
    { id: 4, code: '4000', name: 'Sales', type: 'income', subtype: 'income', balance_cents: 100000 },
  ],
  cost_of_goods_sold: [
    {
      id: 5,
      code: '5000',
      name: 'Materials',
      type: 'expense',
      subtype: 'cost_of_goods_sold',
      balance_cents: 30000,
    },
  ],
  expenses: [
    { id: 7, code: '6000', name: 'Rent', type: 'expense', subtype: 'expense', balance_cents: 20000 },
  ],
  total_income_cents: 100000,
  total_cogs_cents: 30000,
  gross_profit_cents: 70000,
  total_expenses_cents: 20000,
  net_income_cents: 50000,
}

const BALANCE: BalanceSheetReport = {
  as_of: '2026-03-31',
  assets: [
    { id: 1, code: '1000', name: 'Chequing', type: 'asset', subtype: 'bank', balance_cents: 150000 },
  ],
  liabilities: [
    {
      id: 2,
      code: '2000',
      name: 'Accounts payable',
      type: 'liability',
      subtype: 'accounts_payable',
      balance_cents: 50000,
    },
  ],
  equity: [
    {
      id: 3,
      code: '3000',
      name: 'Retained earnings',
      type: 'equity',
      subtype: 'retained_earnings',
      balance_cents: 50000,
    },
  ],
  current_net_income_cents: 50000,
  total_assets_cents: 150000,
  total_liabilities_cents: 50000,
  total_equity_cents: 100000,
  balanced: true,
}

function makeFake() {
  const getProfitAndLoss = vi.fn(async (_slug: string, from: string, to: string) => ({
    ...PNL,
    from,
    to,
  }))
  const getBalanceSheet = vi.fn(async (_slug: string, asOf: string) => ({
    ...BALANCE,
    as_of: asOf,
  }))
  const api = {
    listDeposits: vi.fn(),
    createDeposit: vi.fn(),
    runDepositAction: vi.fn(),
    listCheques: vi.fn(),
    createCheque: vi.fn(),
    runChequeAction: vi.fn(),
    getAccountRegister: vi.fn(),
    listAssets: vi.fn(),
    createAsset: vi.fn(),
    depreciateAsset: vi.fn(),
    disposeAsset: vi.fn(),
    getProfitAndLoss,
    getBalanceSheet,
  } as unknown as ReportsApi
  return { api, getProfitAndLoss, getBalanceSheet }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        path: '/:company/reports/financial-statements',
        name: 'reports-statements',
        component: FinancialStatementsView,
      },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/reports/financial-statements')
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(FinancialStatementsView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper }
}

describe('FinancialStatementsView', () => {
  it('loads the Profit & Loss from the start of the year through today', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    const year = todayDateString().slice(0, 4)
    expect(fake.getProfitAndLoss).toHaveBeenCalledWith('acme', `${year}-01-01`, todayDateString())
    expect(
      (wrapper.get('[data-testid="pnl-from"]').element as HTMLInputElement).value,
    ).toBe(`${year}-01-01`)
    expect((wrapper.get('[data-testid="pnl-to"]').element as HTMLInputElement).value).toBe(
      todayDateString(),
    )

    const table = wrapper.get('[data-testid="pnl-table"]').text()
    expect(table).toContain('Sales')
    expect(table).toContain('Materials')
    expect(table).toContain('Rent')
    expect(wrapper.get('[data-testid="pnl-total-income"]').text()).toBe('1,000.00')
    expect(wrapper.get('[data-testid="pnl-total-cogs"]').text()).toBe('300.00')
    expect(wrapper.get('[data-testid="pnl-gross-profit"]').text()).toBe('700.00')
    expect(wrapper.get('[data-testid="pnl-total-expenses"]').text()).toBe('200.00')
    expect(wrapper.get('[data-testid="pnl-net-income"]').text()).toBe('500.00')
  })

  it('reloads the Profit & Loss for a chosen date range', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="pnl-from"]').setValue('2026-02-01')
    await wrapper.get('[data-testid="pnl-to"]').setValue('2026-02-28')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.getProfitAndLoss).toHaveBeenLastCalledWith(
      'acme',
      '2026-02-01',
      '2026-02-28',
    )
  })

  it('shows the Balance Sheet with sections, current net income, and a balanced badge', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-balance-sheet"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.getBalanceSheet).toHaveBeenCalledWith('acme', todayDateString())
    expect((wrapper.get('[data-testid="balance-as-of"]').element as HTMLInputElement).value).toBe(
      todayDateString(),
    )

    const table = wrapper.get('[data-testid="balance-table"]').text()
    expect(table).toContain('Chequing')
    expect(table).toContain('Accounts payable')
    expect(table).toContain('Retained earnings')
    expect(wrapper.get('[data-testid="balance-total-assets"]').text()).toBe('1,500.00')
    expect(wrapper.get('[data-testid="balance-total-liabilities"]').text()).toBe('500.00')
    expect(wrapper.get('[data-testid="balance-current-net-income"]').text()).toBe('500.00')
    expect(wrapper.get('[data-testid="balance-total-equity"]').text()).toBe('1,000.00')
    expect(wrapper.get('[data-testid="balance-status"]').text()).toBe('Balanced')
  })

  it('flags an out-of-balance Balance Sheet', async () => {
    const fake = makeFake()
    fake.getBalanceSheet.mockResolvedValueOnce({ ...BALANCE, balanced: false })
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-balance-sheet"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="balance-status"]').text()).toBe('Out of balance')
  })

  it('reloads the Balance Sheet for a chosen as-of date', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-balance-sheet"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="balance-as-of"]').setValue('2026-04-30')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.getBalanceSheet).toHaveBeenLastCalledWith('acme', '2026-04-30')
  })
})
