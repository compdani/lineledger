// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { todayDateString, type AccountSummary } from '@/accounting/api'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import { en } from '@/i18n/en'
import type {
  AccountRegisterResult,
  ChequeSummary,
  DepositSummary,
  ReportsApi,
} from '@/reports/api'
import BankingView from './BankingView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.clearAllMocks()
})

function account(
  id: number,
  code: string,
  name: string,
  type: string,
  subtype: string,
): AccountSummary {
  return {
    id,
    parent_id: 0,
    code,
    name,
    type,
    subtype,
    normal_balance: type === 'asset' || type === 'expense' ? 'debit' : 'credit',
    description: '',
    active: true,
    system: false,
    balance_cents: 0,
    updated: '2026-01-01 00:00:00.000Z',
  }
}

const ACCOUNTS = [
  account(1, '1000', 'Chequing', 'asset', 'bank'),
  account(4, '4000', 'Sales', 'income', 'income'),
  account(7, '6000', 'Utilities', 'expense', 'expense'),
  account(8, '2100', 'Credit Card', 'liability', 'credit_card'),
]

function deposit(overrides: Partial<DepositSummary> = {}): DepositSummary {
  return {
    id: 1,
    deposit_no: 'DEP-000001',
    deposit_date: '2026-05-01',
    amount_cents: 12500,
    status: 'draft',
    memo: 'May deposits',
    updated: '2026-05-01 00:00:00.000Z',
    ...overrides,
  }
}

function cheque(overrides: Partial<ChequeSummary> = {}): ChequeSummary {
  return {
    id: 8,
    cheque_no: 'CHQ-000008',
    cheque_date: '2026-05-02',
    payee_name: 'Hydro One',
    amount_cents: 5650,
    status: 'draft',
    memo: '',
    updated: '2026-05-02 00:00:00.000Z',
    ...overrides,
  }
}

const REGISTER: AccountRegisterResult = {
  account_id: 1,
  account_code: '1000',
  account_name: 'Chequing',
  opening_balance_cents: 50000,
  closing_balance_cents: 62500,
  entries: [
    {
      journal_entry_id: 40,
      entry_no: 'JE-000040',
      entry_date: '2026-05-03',
      memo: 'Deposit DEP-000001',
      source_kind: 'deposit',
      debit_cents: 12500,
      credit_cents: 0,
      running_balance_cents: 62500,
    },
  ],
}

function makeFake() {
  const listDeposits = vi.fn(async () => ({
    items: [
      deposit({ id: 1, status: 'draft' }),
      deposit({ id: 2, deposit_no: 'DEP-000002', status: 'posted' }),
      deposit({ id: 3, deposit_no: 'DEP-000003', status: 'voided' }),
    ],
  }))
  const createDeposit = vi.fn(async (_slug: string, payload: { deposit_no?: string }) => ({
    ...deposit({ id: 99, deposit_no: payload.deposit_no ?? 'DEP-000099' }),
    bank_account_id: 1,
    lines: [],
  }))
  const runDepositAction = vi.fn(async (_slug: string, id: number, action: string) => ({
    ...deposit({ id, status: action === 'post' ? 'posted' : 'voided' }),
    bank_account_id: 1,
    lines: [],
  }))
  const listCheques = vi.fn(async () => ({
    items: [
      cheque({ id: 8, status: 'draft' }),
      cheque({ id: 9, cheque_no: 'CHQ-000009', status: 'posted' }),
    ],
  }))
  const createCheque = vi.fn(async (_slug: string, payload: { cheque_no?: string }) => ({
    ...cheque({ id: 98, cheque_no: payload.cheque_no ?? 'CHQ-000098' }),
    bank_account_id: 1,
    lines: [],
  }))
  const runChequeAction = vi.fn(async (_slug: string, id: number, action: string) => ({
    ...cheque({ id, status: action === 'post' ? 'posted' : 'voided' }),
    bank_account_id: 1,
    lines: [],
  }))
  const getAccountRegister = vi.fn(async () => REGISTER)
  const api = {
    listDeposits,
    createDeposit,
    runDepositAction,
    listCheques,
    createCheque,
    runChequeAction,
    getAccountRegister,
    listRegisterAccounts: vi.fn(async () => ({ items: [ACCOUNTS[0]!, ACCOUNTS[3]!] })),
    listAssets: vi.fn(),
    createAsset: vi.fn(),
    depreciateAsset: vi.fn(),
    disposeAsset: vi.fn(),
    getProfitAndLoss: vi.fn(),
    getBalanceSheet: vi.fn(),
  } as unknown as ReportsApi
  const accounts = {
    listAllAccounts: vi.fn(async () => ACCOUNTS),
  }
  return {
    api,
    accounts,
    listDeposits,
    createDeposit,
    runDepositAction,
    listCheques,
    createCheque,
    runChequeAction,
    getAccountRegister,
  }
}

async function mountView(fake: ReturnType<typeof makeFake>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/banking', name: 'banking', component: BankingView },
      { path: '/:company/banking/review', name: 'banking-review', component: { template: '<div />' } },
      { path: '/:company/banking/rules', name: 'banking-rules', component: { template: '<div />' } },
      { path: '/:company/banking/reconcile', name: 'banking-reconcile', component: { template: '<div />' } },
      { path: '/:company/banking/imports', name: 'banking-statement-imports', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/acme/banking')
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(BankingView, {
    props: { api: fake.api, accounts: fake.accounts },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper }
}

describe('BankingView', () => {
  it('lists deposits with statuses and exact amounts', async () => {
    rememberMe({
      id: 'user-1',
      email: 'ada@example.test',
      name: 'Ada',
      locale: 'en',
      audience: 'staff',
      companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
    })
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.listDeposits).toHaveBeenCalledWith('acme')
    await wrapper.get('[data-testid="banking-actions"] button').trigger('click')
    expect(wrapper.get('[data-testid="banking-rules-link"]').attributes('href')).toBe('/acme/banking/rules')
    expect(wrapper.get('[data-testid="banking-reconcile-link"]').attributes('href')).toBe('/acme/banking/reconcile')
    expect(wrapper.get('[data-testid="banking-statement-import-link"]').attributes('href')).toBe(
      '/acme/banking/imports',
    )
    expect(fake.listCheques).toHaveBeenCalledWith('acme')
    const table = wrapper.get('[data-testid="deposit-table"]').text()
    expect(table).toContain('DEP-000001')
    expect(table).toContain('DEP-000002')
    expect(table).toContain('125.00')
    expect(wrapper.get('[data-testid="deposit-status-1"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="deposit-status-2"]').text()).toBe('Posted')
    expect(wrapper.get('[data-testid="deposit-status-3"]').text()).toBe('Void')
    expect(wrapper.find('[data-testid="post-deposit-1"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="void-deposit-2"]').exists()).toBe(true)
  })

  it('posts a draft deposit and reloads the lists', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="post-deposit-1"]').trigger('click')
    await flushPromises()

    expect(fake.runDepositAction).toHaveBeenCalledWith('acme', 1, 'post', undefined)
    expect(fake.listDeposits).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[role="status"]').text()).toContain('DEP-000001')
  })

  it('creates a deposit with signed exact-cent lines and a positive total', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="new-deposit"]').trigger('click')
    await wrapper.get('[data-testid="deposit-line-account"]').setValue('4')
    await wrapper.get('[data-testid="deposit-line-description"]').setValue('Daily sales')
    await wrapper.get('[data-testid="deposit-line-amount"]').setValue('130.00')
    await wrapper.get('[data-testid="add-deposit-line"]').trigger('click')
    await flushPromises()

    const lineAccounts = wrapper.findAll('[data-testid="deposit-line-account"]')
    await lineAccounts[1].setValue('7')
    const descriptions = wrapper.findAll('[data-testid="deposit-line-description"]')
    await descriptions[1].setValue('Bank fee')
    const amounts = wrapper.findAll('[data-testid="deposit-line-amount"]')
    await amounts[1].setValue('-5.00')
    await flushPromises()

    expect(wrapper.get('[data-testid="deposit-total"]').text()).toBe('125.00')

    await wrapper.get('[data-testid="deposit-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createDeposit).toHaveBeenCalledWith('acme', {
      bank_account_id: 1,
      deposit_date: todayDateString(),
      memo: '',
      lines: [
        { account_id: 4, description: 'Daily sales', amount_cents: 13000 },
        { account_id: 7, description: 'Bank fee', amount_cents: -500 },
      ],
    })
    expect(fake.listDeposits).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="deposit-form"]').exists()).toBe(false)
  })

  it('requires a server confirmation before voiding a deposit', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="void-deposit-2"]').trigger('click')
    expect(wrapper.get('[data-testid="deposit-void-confirm"]').text()).toContain('DEP-000002')
    expect(fake.runDepositAction).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="deposit-void-yes"]').trigger('click')
    await flushPromises()

    expect(fake.runDepositAction).toHaveBeenCalledWith('acme', 2, 'void', undefined)
    expect(fake.listDeposits).toHaveBeenCalledTimes(2)
  })

  it('lists cheques and creates one with tax, then posts it', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-cheques"]').trigger('click')
    await flushPromises()

    const table = wrapper.get('[data-testid="cheque-table"]').text()
    expect(table).toContain('CHQ-000008')
    expect(table).toContain('Hydro One')
    expect(table).toContain('56.50')

    await wrapper.get('[data-testid="new-cheque"]').trigger('click')
    await wrapper.get('[data-testid="cheque-payee"]').setValue('Hydro One')
    await wrapper.get('[data-testid="cheque-line-account"]').setValue('7')
    await wrapper.get('[data-testid="cheque-line-description"]').setValue('Utilities')
    await wrapper.get('[data-testid="cheque-line-amount"]').setValue('50.00')
    await wrapper.get('[data-testid="cheque-line-tax"]').setValue('6.50')
    await flushPromises()

    expect(wrapper.get('[data-testid="cheque-total"]').text()).toBe('56.50')

    await wrapper.get('[data-testid="cheque-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.createCheque).toHaveBeenCalledWith('acme', {
      bank_account_id: 1,
      payee_name: 'Hydro One',
      cheque_date: todayDateString(),
      memo: '',
      lines: [
        {
          account_id: 7,
          description: 'Utilities',
          amount_cents: 5000,
          tax_cents: 650,
        },
      ],
    })
    expect(wrapper.find('[data-testid="cheque-form"]').exists()).toBe(false)

    await wrapper.get('[data-testid="post-cheque-8"]').trigger('click')
    await flushPromises()

    expect(fake.runChequeAction).toHaveBeenCalledWith('acme', 8, 'post', undefined)
  })

  it('shows the account register with opening, running, and closing balances', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-register"]').trigger('click')
    await flushPromises()

    const year = todayDateString().slice(0, 4)
    expect(fake.getAccountRegister).toHaveBeenCalledWith('acme', 1, `${year}-01-01`, todayDateString())

    const table = wrapper.get('[data-testid="register-table"]').text()
    expect(table).toContain('JE-000040')
    expect(table).toContain('Deposit')
    expect(table).toContain('125.00')
    expect(wrapper.get('[data-testid="register-opening"]').text()).toBe('500.00')
    expect(wrapper.get('[data-testid="register-closing"]').text()).toBe('625.00')
  })

  it('filters cleared rows without changing the remaining running balance', async () => {
    const fake = makeFake()
    const cleared = { ...REGISTER.entries[0], cleared: true }
    const outstanding = { ...cleared, journal_entry_id: 41, entry_no: 'JE-000041', entry_date: '2026-05-04', cleared: false, running_balance_cents: 65000 }
    fake.getAccountRegister.mockResolvedValueOnce({
      ...REGISTER,
      cleared_balance_cents: 12500,
      ledger_balance_cents: 65000,
      entries: [cleared, outstanding],
    })
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="tab-register"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="register-cleared-balance"]').text()).toBe('125.00')
    expect(wrapper.get('[data-testid="register-row-1"]').text()).toContain('JE-000040')
    await wrapper.get('[data-testid="register-show-cleared"]').setValue(false)
    const table = wrapper.get('[data-testid="register-table"]').text()
    expect(table).not.toContain('JE-000040')
    expect(table).toContain('JE-000041')
    expect(table).toContain('650.00')
    expect(fake.getAccountRegister).toHaveBeenCalledOnce()
  })

  it('sorts in account currency and hides both unsettled void legs with cleared lines', async () => {
    const fake = makeFake()
    const first = REGISTER.entries[0]!
    const rows = [
      { ...first, entry_no: 'JE-1', entry_date: '2026-05-01', debit_cents: 19000, account_amounts: { signed_cents: 7000, running_balance_cents: 7000, missing: false } },
      { ...first, entry_no: 'JE-2', entry_date: '2026-05-02', debit_cents: 14000, account_amounts: { signed_cents: 10000, running_balance_cents: 17000, missing: false } },
      { ...first, entry_no: 'JE-3', entry_date: '2026-05-03', debit_cents: 0, credit_cents: 5000, unsettled_void: true, account_amounts: { signed_cents: 0, running_balance_cents: 17000, missing: true } },
      { ...first, entry_no: 'JE-4', entry_date: '2026-05-04', debit_cents: 5000, unsettled_void: true, account_amounts: { signed_cents: 0, running_balance_cents: 17000, missing: true } },
    ]
    fake.getAccountRegister.mockResolvedValueOnce({
      ...REGISTER,
      ledger_balance_cents: 33000,
      account_currency: { code: 'EUR', home_code: 'USD', opening_balance_cents: 0, closing_balance_cents: 17000, ledger_balance_cents: 17000, cleared_balance_cents: 0 },
      entries: rows,
    })
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="tab-register"]').trigger('click')
    await flushPromises()

    const row = (index: number) => wrapper.get(`[data-testid="register-row-${index}"]`)
    expect(row(0).text()).toContain('JE-4')
    expect(wrapper.findAll('[data-testid="register-void-mark"]')).toHaveLength(2)
    expect(wrapper.findAll('[data-testid="missing-account-amount"]')).toHaveLength(2)
    expect(wrapper.get('[data-testid="account-currency-notice"]').text()).toContain('EUR')
    expect(wrapper.get('[data-testid="home-ledger-balance"]').text()).toContain('330.00 USD')
    expect(wrapper.get('[data-testid="register-closing"]').text()).toBe('170.00')
    const deposit = wrapper.get('[data-testid="register-sort-deposit"]')
    await deposit.trigger('click')
    expect(row(0).text()).toMatch(/JE-2.*100.00.*170.00/)
    expect(deposit.element.parentElement?.getAttribute('aria-sort')).toBe('descending')
    await deposit.trigger('click')
    expect(row(0).text()).toContain('JE-4')
    expect(deposit.element.parentElement?.getAttribute('aria-sort')).toBe('ascending')
    await wrapper.get('[data-testid="register-show-cleared"]').setValue(false)
    expect(wrapper.findAll('[data-testid="register-void-mark"]')).toHaveLength(0)
    expect(row(0).text()).toContain('JE-1')
  })

  it('pages the sorted register and resets to the first page on sort', async () => {
    const fake = makeFake()
    fake.getAccountRegister.mockResolvedValueOnce({
      ...REGISTER,
      entries: Array.from({ length: 52 }, (_, i) => ({
        ...REGISTER.entries[0]!, journal_entry_id: i + 1, entry_no: `JE-${String(i + 1).padStart(3, '0')}`,
      })),
    })
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="tab-register"]').trigger('click')
    await flushPromises()
    const rows = () => wrapper.findAll('[data-testid^="register-row-"]')
    expect(rows()).toHaveLength(50)
    expect(rows()[0]?.text()).toContain('JE-052')
    await wrapper.get('button[aria-label="Next"]').trigger('click')
    expect(rows()).toHaveLength(2)
    expect(rows()[0]?.text()).toContain('JE-002')
    await wrapper.get('[data-testid="register-sort-date"]').trigger('click')
    expect(rows()).toHaveLength(50)
    expect(rows()[0]?.text()).toContain('JE-001')
  })

  it('loads the register when another account is chosen', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="tab-register"]').trigger('click')
    await flushPromises()
    fake.getAccountRegister.mockClear()
    await wrapper.get('[data-testid="register-account"]').setValue('8')
    await flushPromises()
    expect(fake.getAccountRegister).toHaveBeenCalledOnce()
    expect(fake.getAccountRegister.mock.calls[0]![1 as never]).toBe(8)
  })

  it('names each register source in words', async () => {
    const fake = makeFake()
    const kinds = { '': 'Journal entry', cheque: 'Check', cheque_void: 'Check void', ar_payment: 'Customer payment', ap_payment: 'Bill payment', sales_receipt: 'Sales receipt' }
    fake.getAccountRegister.mockResolvedValueOnce({ ...REGISTER, entries: Object.keys(kinds).map((source_kind, index) => ({ ...REGISTER.entries[0]!, journal_entry_id: 50 + index, source_kind })) })
    const { wrapper } = await mountView(fake)
    await wrapper.get('[data-testid="tab-register"]').trigger('click')
    await flushPromises()
    Object.values(kinds).forEach((label, index) => {
      expect(wrapper.findAll(`[data-testid="register-row-${Object.keys(kinds).length - 1 - index}"] td`).map((cell) => cell.text())).toContain(label)
    })
  })

  it('reloads the register for a chosen account and date range', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="tab-register"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="register-account"]').setValue('8')
    await wrapper.get('[data-testid="register-from"]').setValue('2026-02-01')
    await wrapper.get('[data-testid="register-to"]').setValue('2026-02-28')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.getAccountRegister).toHaveBeenLastCalledWith(
      'acme',
      8,
      '2026-02-01',
      '2026-02-28',
    )
  })
})
