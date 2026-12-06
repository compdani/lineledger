// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type {
  BankReconciliationAccountOption,
  BankReconciliationApi,
  BankReconciliationDetail,
  BankReconciliationSession,
  BankReconciliationWorkspace,
} from '@/banking/reconciliationApi'
import { en } from '@/i18n/en'
import BankReconciliationsView from './BankReconciliationsView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

const BANK_ACCOUNTS: BankReconciliationAccountOption[] = [
  { id: 10, code: '1000', name: 'Operating Chequing', subtype: 'bank', currency_code: 'CAD' },
  { id: 11, code: '2100', name: 'Corporate Visa', subtype: 'credit_card', currency_code: 'CAD' },
  {
    id: 12,
    code: '1050',
    name: 'USD Account',
    subtype: 'bank',
    currency_code: 'USD',
    foreign_currency: 'USD',
  },
]

function makeWorkspace(overrides: Partial<BankReconciliationWorkspace> = {}): BankReconciliationWorkspace {
  return {
    company_currency_code: 'CAD',
    accounts: BANK_ACCOUNTS,
    expense_accounts: [{ id: 60, code: '6010', name: 'Bank Fees', type: 'expense', subtype: 'expense' }],
    income_accounts: [
      { id: 49, code: '4900', name: 'Interest Income', type: 'income', subtype: 'other_income' },
    ],
    selected_account_id: 10,
    selected_account: BANK_ACCOUNTS[0] ?? null,
    defaults: {
      statement_date: '2026-02-28',
      beginning_balance_cents: 25000,
      service_charge_account_id: 60,
      interest_earned_account_id: 49,
    },
    current: null,
    history: [
      {
        id: 1,
        account_id: 10,
        statement_date: '2026-01-31',
        beginning_balance_cents: 0,
        ending_balance_cents: 25000,
        service_charge_cents: 1000,
        interest_earned_cents: 500,
        status: 'completed',
        completed_at: '2026-02-01 12:00:00Z',
        completed_by_name: 'Alice Owner',
        can_undo: true,
      },
    ],
    latest_completed_id: 1,
    ...overrides,
  }
}

function makeSession(overrides: Partial<BankReconciliationSession> = {}): BankReconciliationSession {
  return {
    id: 2,
    account_id: 10,
    account_code: '1000',
    account_name: 'Operating Chequing',
    account_subtype: 'bank',
    currency_code: 'CAD',
    company_currency_code: 'CAD',
    statement_date: '2026-02-28',
    beginning_balance_cents: 25000,
    ending_balance_cents: 40000,
    cleared_balance_cents: 25000,
    difference_cents: 15000,
    service_charge_cents: 0,
    service_charge_account_id: null,
    service_charge_entry_id: null,
    interest_earned_cents: 0,
    interest_earned_account_id: null,
    interest_earned_entry_id: null,
    status: 'in_progress',
    marked_line_ids: [],
    can_undo: false,
    payments: [
      {
        id: 201,
        journal_entry_id: 50,
        entry_no: 'JE-000050',
        entry_date: '2026-02-10',
        memo: 'Office rent',
        payment_method: 'Cheque',
        payment_method_kind: 'cheque',
        amount_cents: 5000,
        home_amount_cents: 5000,
        amount_missing: false,
        marked: false,
      },
    ],
    deposits: [
      {
        id: 202,
        journal_entry_id: 51,
        entry_no: 'JE-000051',
        entry_date: '2026-02-12',
        memo: 'Customer payment',
        amount_cents: 20000,
        home_amount_cents: 20000,
        amount_missing: false,
        marked: false,
      },
    ],
    payments_marked_count: 0,
    payments_marked_cents: 0,
    deposits_marked_count: 0,
    deposits_marked_cents: 0,
    missing_amount_count: 0,
    ...overrides,
  }
}

function makeDetail(overrides: Partial<BankReconciliationDetail> = {}): BankReconciliationDetail {
  return {
    id: 1,
    account_id: 10,
    account_code: '1000',
    account_name: 'Operating Chequing',
    account_subtype: 'bank',
    currency_code: 'CAD',
    company_currency_code: 'CAD',
    statement_date: '2026-01-31',
    beginning_balance_cents: 0,
    ending_balance_cents: 25000,
    cleared_balance_cents: 25000,
    difference_cents: 0,
    service_charge_cents: 1000,
    service_charge_account_id: 60,
    service_charge_account_code: '6010',
    service_charge_entry_id: 30,
    service_charge_entry_no: 'JE-000030',
    interest_earned_cents: 500,
    interest_earned_account_id: 49,
    interest_earned_account_code: '4900',
    interest_earned_entry_id: 31,
    interest_earned_entry_no: 'JE-000031',
    status: 'completed',
    marked_line_ids: [101, 102],
    completed_at: '2026-02-01 12:00:00Z',
    completed_by_name: 'Alice Owner',
    can_undo: true,
    deposits: [
      {
        id: 101,
        journal_entry_id: 20,
        entry_no: 'JE-000020',
        entry_date: '2026-01-15',
        memo: 'Opening deposit',
        amount_cents: 26000,
        home_amount_cents: 26000,
        amount_missing: false,
        marked: true,
      },
    ],
    payments: [
      {
        id: 102,
        journal_entry_id: 30,
        entry_no: 'JE-000030',
        entry_date: '2026-01-31',
        memo: 'Bank service charge',
        amount_cents: 1000,
        home_amount_cents: 1000,
        amount_missing: false,
        marked: true,
      },
    ],
    deposits_total_cents: 26000,
    payments_total_cents: 1000,
    deposits_count: 1,
    payments_count: 1,
    missing_amount_count: 0,
    ...overrides,
  }
}

function makeFakeApi(workspace: BankReconciliationWorkspace = makeWorkspace()) {
  const getWorkspace = vi.fn(async () => workspace)
  const getDetail = vi.fn(async () => makeDetail())
  const begin = vi.fn(async () => makeSession())
  const updateDetails = vi.fn(async () =>
    makeSession({ ending_balance_cents: 45000, difference_cents: 20000 }),
  )
  const replaceMarkedLines = vi.fn(async () =>
    makeSession({
      marked_line_ids: [201, 202],
      cleared_balance_cents: 40000,
      difference_cents: 0,
      payments_marked_count: 1,
      payments_marked_cents: 5000,
      deposits_marked_count: 1,
      deposits_marked_cents: 20000,
    }),
  )
  const toggleMark = vi.fn(async () =>
    makeSession({
      marked_line_ids: [202],
      cleared_balance_cents: 45000,
      difference_cents: -5000,
      deposits_marked_count: 1,
      deposits_marked_cents: 20000,
      deposits: [{ ...makeSession().deposits[0]!, marked: true }],
    }),
  )
  const complete = vi.fn(async () => makeDetail({ id: 2, statement_date: '2026-02-28' }))
  const cancel = vi.fn(async () => ({ id: 2, was_completed: false }))
  const undo = vi.fn(async () => ({ id: 1, was_completed: true }))

  const api: BankReconciliationApi = {
    getWorkspace,
    getDetail,
    begin,
    beginWithStatement: vi.fn(async () => makeSession()),
    statementMetadata: vi.fn(async () => ({
      filename: 'statement.pdf',
      read: true,
      ending_balance_cents: 40000,
      statement_date: '2026-02-28',
      begin_date: '2026-02-01',
      currency: 'CAD',
    })),
    updateDetails,
    replaceMarkedLines,
    toggleMark,
    complete,
    cancel,
    undo,
  }
  return {
    api,
    getWorkspace,
    getDetail,
    begin,
    beginWithStatement: vi.fn(async () => makeSession()),
    statementMetadata: vi.fn(async () => ({
      filename: 'statement.pdf',
      read: true,
      ending_balance_cents: 40000,
      statement_date: '2026-02-28',
      begin_date: '2026-02-01',
      currency: 'CAD',
    })),
    updateDetails,
    replaceMarkedLines,
    toggleMark,
    complete,
    cancel,
    undo,
  }
}

async function mountView(
  fake: ReturnType<typeof makeFakeApi>,
  opts: { path?: string } = {},
) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/banking/reconcile', name: 'banking-reconcile', component: BankReconciliationsView },
      {
        path: '/:company/banking/reconciliations/:id',
        name: 'banking-reconciliation-show',
        component: BankReconciliationsView,
      },
      { path: '/:company/banking', name: 'banking', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
      { path: '/companies', name: 'companies', component: { template: '<div />' } },
      { path: '/settings/profile', name: 'profile', component: { template: '<div />' } },
      { path: '/login', name: 'staff-login', component: { template: '<div />' } },
    ],
  })
  await router.push(opts.path ?? '/acme/banking/reconcile')
  await router.isReady()

  const i18n = createI18n({
    legacy: false,
    locale: 'en',
    fallbackLocale: 'en',
    messages: { en },
  })
  const wrapper = mount(BankReconciliationsView, {
    props: { api: fake.api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('BankReconciliationsView', () => {
  it('renders account selector with bank and credit card accounts, history, and opens detail view', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake)

    expect(fake.getWorkspace).toHaveBeenCalledWith('acme', null)
    expect(wrapper.get('[data-testid="reconcile-subtitle"]').text()).toContain('2026-01-31')

    const selectText = wrapper.get('[data-testid="reconcile-account-select"]').text()
    expect(selectText).toContain('1000 — Operating Chequing (Bank)')
    expect(selectText).toContain('2100 — Corporate Visa (Credit card)')

    const historyText = wrapper.get('[data-testid="reconciliation-history-table"]').text()
    expect(historyText).toContain('2026-01-31')
    expect(historyText).toContain('250.00')
    expect(historyText).toContain('Alice Owner')

    await wrapper.get('[data-testid="history-open-1"]').trigger('click')
    await flushPromises()

    expect(fake.getDetail).toHaveBeenCalledWith('acme', 1)
    expect(wrapper.get('[data-testid="reconciliation-detail"]').text()).toContain('Reconciliation #1')
    expect(wrapper.get('[data-testid="detail-deposits-subtotal"]').text()).toBe('260.00')
    expect(wrapper.get('[data-testid="detail-payments-subtotal"]').text()).toBe('10.00')

    await wrapper.get('[data-testid="detail-back"]').trigger('click')
    await flushPromises()
    expect(fake.getWorkspace).toHaveBeenLastCalledWith('acme', 10)
  })

  it('reads a dropped statement, keeps typed values, and posts the file with Begin', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="open-begin-reconciliation"]').trigger('click')
    // A value the user already typed must survive the auto-fill.
    await wrapper.get('[data-testid="ending-balance-input"]').setValue('999.00')

    const file = new File(['OFXHEADER:100\n<OFX>'], 'statement.ofx', {
      type: 'application/x-ofx',
    })
    const input = wrapper.get('[data-testid="statement-autofill-input"]')
    Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
    await input.trigger('change')
    await flushPromises()

    expect(fake.api.statementMetadata).toHaveBeenCalledWith('acme', file)
    expect((wrapper.get('[data-testid="ending-balance-input"]').element as HTMLInputElement).value).toBe('999.00')
    expect((wrapper.get('[data-testid="statement-date-input"]').element as HTMLInputElement).value).toBe('2026-02-28')
    expect(wrapper.get('[data-testid="statement-autofill-notice"]').text()).toContain('Filled from your statement')

    // A blank ending balance is filled from the statement.
    await wrapper.get('[data-testid="ending-balance-input"]').setValue('')
    Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
    await input.trigger('change')
    await flushPromises()
    expect((wrapper.get('[data-testid="ending-balance-input"]').element as HTMLInputElement).value).toBe('400.00')

    await wrapper.get('[data-testid="begin-reconciliation-form"]').trigger('submit')
    await flushPromises()

    expect(fake.api.beginWithStatement).toHaveBeenCalledWith(
      'acme',
      {
        account_id: 10,
        statement_date: '2026-02-28',
        ending_balance_cents: 40000,
      },
      file,
    )
  })

  it('switches accounts and reloads the workspace', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="reconcile-account-select"]').setValue('11')
    await flushPromises()

    expect(fake.getWorkspace).toHaveBeenLastCalledWith('acme', 11)
  })

  it('begins a reconciliation with smart defaults, synced dates, and exact cents', async () => {
    const fake = makeFakeApi()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="open-begin-reconciliation"]').trigger('click')
    expect((wrapper.get('[data-testid="statement-date-input"]').element as HTMLInputElement).value).toBe('2026-02-28')
    expect(wrapper.get('[data-testid="begin-beginning-balance"]').text()).toBe('250.00')

    // Changing statement date carries service charge and interest dates along.
    await wrapper.get('[data-testid="statement-date-input"]').setValue('2026-03-31')
    await flushPromises()
    expect((wrapper.get('[data-testid="service-charge-date-input"]').element as HTMLInputElement).value).toBe('2026-03-31')
    expect((wrapper.get('[data-testid="interest-date-input"]').element as HTMLInputElement).value).toBe('2026-03-31')

    await wrapper.get('[data-testid="ending-balance-input"]').setValue('400.00')
    await wrapper.get('[data-testid="service-charge-amount-input"]').setValue('15.00')
    await wrapper.get('[data-testid="interest-amount-input"]').setValue('2.50')

    await wrapper.get('[data-testid="begin-reconciliation-form"]').trigger('submit')
    await flushPromises()

    expect(fake.begin).toHaveBeenCalledWith('acme', {
      account_id: 10,
      statement_date: '2026-03-31',
      ending_balance_cents: 40000,
      service_charge: { cents: 1500, date: '2026-03-31', account_id: 60 },
      interest_earned: { cents: 250, date: '2026-03-31', account_id: 49 },
    })
    expect(wrapper.get('[data-testid="active-session-bar"]').text()).toContain('1000 — Operating Chequing')
  })

  it('marks lines, updates difference, edits details, and completes only when difference is zero', async () => {
    const fake = makeFakeApi(makeWorkspace({ current: makeSession() }))
    const { wrapper } = await mountView(fake)

    // Out of balance -> Reconcile now must be disabled.
    expect(wrapper.get('[data-testid="reconciliation-difference"]').text()).toBe('150.00')
    expect((wrapper.get('[data-testid="reconcile-now"]').element as HTMLButtonElement).disabled).toBe(true)

    // Toggle one deposit line.
    await wrapper.get('[data-testid="toggle-line-202"]').trigger('click')
    await flushPromises()
    expect(fake.toggleMark).toHaveBeenCalledWith('acme', 2, 202)
    expect(wrapper.get('[data-testid="reconciliation-difference"]').text()).toBe('-50.00')

    // Mark all payments -> fake returns difference 0 -> Reconcile now becomes enabled.
    await wrapper.get('[data-testid="mark-all-payments"]').trigger('click')
    await flushPromises()
    expect(fake.replaceMarkedLines).toHaveBeenCalledWith('acme', 2, [202, 201])
    expect(wrapper.get('[data-testid="reconciliation-difference"]').text()).toBe('0.00')
    expect((wrapper.get('[data-testid="reconcile-now"]').element as HTMLButtonElement).disabled).toBe(false)

    // Complete reconciliation and reload workspace.
    fake.getWorkspace.mockResolvedValueOnce(makeWorkspace({ current: null }))
    await wrapper.get('[data-testid="reconcile-now"]').trigger('click')
    await flushPromises()
    expect(fake.complete).toHaveBeenCalledWith('acme', 2)
    expect(wrapper.get('[role="status"]').text()).toContain('Reconciliation complete.')
  })

  it('edits active reconciliation details in place', async () => {
    const fake = makeFakeApi(makeWorkspace({ current: makeSession() }))
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="open-edit-details"]').trigger('click')
    await wrapper.get('[data-testid="edit-ending-balance-input"]').setValue('450.00')
    await wrapper.get('[data-testid="edit-reconciliation-form"]').trigger('submit')
    await flushPromises()

    expect(fake.updateDetails).toHaveBeenCalledWith('acme', 2, {
      statement_date: '2026-02-28',
      beginning_balance_cents: 25000,
      ending_balance_cents: 45000,
    })
    expect(wrapper.get('[data-testid="summary-ending"]').text()).toBe('450.00')
  })

  it('closes the begin and edit dialogs on cancel', async () => {
    for (const [session, open] of [[null, 'open-begin-reconciliation'], [makeSession(), 'open-edit-details']] as const) {
      const { wrapper } = await mountView(session ? makeFakeApi(makeWorkspace({ current: session })) : makeFakeApi())
      const opened = () => wrapper.findAll('dialog').filter((dialog) => (dialog.element as HTMLDialogElement).open)
      await wrapper.get(`[data-testid="${open}"]`).trigger('click')
      await flushPromises()
      expect(opened(), open).toHaveLength(1)
      await opened()[0]!.trigger('cancel')
      await flushPromises()
      expect(opened(), open).toHaveLength(0)
      wrapper.unmount()
    }
  })

  it('requires confirmation before cancelling an in-progress reconciliation or undoing the latest', async () => {
    const fakeActive = makeFakeApi(makeWorkspace({ current: makeSession() }))
    const { wrapper: activeWrapper } = await mountView(fakeActive)

    await activeWrapper.get('[data-testid="cancel-reconciliation"]').trigger('click')
    expect(activeWrapper.find('[data-testid="cancel-confirm"]').exists()).toBe(true)
    expect(fakeActive.cancel).not.toHaveBeenCalled()

    fakeActive.getWorkspace.mockResolvedValueOnce(makeWorkspace({ current: null }))
    await activeWrapper.get('[data-testid="cancel-confirm-yes"]').trigger('click')
    await flushPromises()
    expect(fakeActive.cancel).toHaveBeenCalledWith('acme', 2)

    const fakeHistory = makeFakeApi(makeWorkspace({ current: null }))
    const { wrapper: historyWrapper } = await mountView(fakeHistory)

    await historyWrapper.get('[data-testid="undo-last-reconciliation"]').trigger('click')
    expect(historyWrapper.find('[data-testid="undo-confirm"]').exists()).toBe(true)
    expect(fakeHistory.undo).not.toHaveBeenCalled()

    fakeHistory.getWorkspace.mockResolvedValueOnce(
      makeWorkspace({ history: [], latest_completed_id: null }),
    )
    await historyWrapper.get('[data-testid="undo-confirm-yes"]').trigger('click')
    await flushPromises()
    expect(fakeHistory.undo).toHaveBeenCalledWith('acme', 1)
  })

  it('displays foreign-currency notices and missing-amount warnings', async () => {
    const foreignSession = makeSession({
      account_id: 12,
      account_code: '1050',
      account_name: 'USD Account',
      currency_code: 'USD',
      foreign_currency: 'USD',
      missing_amount_count: 1,
      deposits: [
        {
          id: 301,
          journal_entry_id: 60,
          entry_no: 'JE-000060',
          entry_date: '2026-02-15',
          memo: 'Legacy entry',
          amount_cents: 0,
          home_amount_cents: 5000,
          amount_missing: true,
          marked: false,
        },
      ],
    })
    const fake = makeFakeApi(
      makeWorkspace({
        selected_account_id: 12,
        selected_account: BANK_ACCOUNTS[2] ?? null,
        current: foreignSession,
      }),
    )
    const { wrapper } = await mountView(fake)

    expect(wrapper.get('[data-testid="account-currency-notice"]').text()).toContain('USD')
    expect(wrapper.get('[data-testid="missing-account-amount-notice"]').text()).toContain('USD')
  })
})
