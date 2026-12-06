// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { AccountSummary } from '@/accounting/api'
import type { ContactRecord } from '@/contacts/api'
import { en } from '@/i18n/en'
import {
  PayrollApiError,
  type PayRunItemResult,
  type PayRunResult,
  type PayrollApi,
  type PayrollChequeSummary,
} from '@/payroll/api'
import PayRunsView from './PayRunsView.vue'

afterEach(() => {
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
  account(10, '1000', 'Chequing', 'asset', 'bank'),
  account(40, '5000', 'Wages expense', 'expense', 'expense'),
  account(41, '5010', 'Employer taxes', 'expense', 'expense'),
  account(50, '2100', 'Payroll tax payable', 'liability', 'liability'),
  account(51, '2110', 'EI payable', 'liability', 'liability'),
  account(52, '2120', 'Income tax payable', 'liability', 'liability'),
]

function contact(id: number, displayName: string): ContactRecord {
  return {
    id,
    display_name: displayName,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: false,
    is_vendor: false,
    is_employee: true,
    billing_line1: '',
    billing_line2: '',
    billing_city: '',
    billing_region: '',
    billing_postal_code: '',
    billing_country: 'CA',
    shipping_line1: '',
    shipping_line2: '',
    shipping_city: '',
    shipping_region: '',
    shipping_postal_code: '',
    shipping_country: 'CA',
    notes: '',
    active: true,
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
  }
}

function line(contactId: number, overrides: Partial<PayRunItemResult> = {}): PayRunItemResult {
  return {
    id: contactId * 10,
    contact_id: contactId,
    hours: '80',
    regular_pay_cents: 300000,
    vacation_pay_cents: 12000,
    gross_cents: 312000,
    tax_withheld_cents: 0,
    employee_deductions_cents: 80000,
    employer_tax_cents: 0,
    employer_contributions_cents: 12000,
    net_pay_cents: 237000,
    ...overrides,
  }
}

function payRun(id: number, overrides: Partial<PayRunResult> = {}): PayRunResult {
  return {
    id,
    pay_run_no: `PR-${String(id).padStart(6, '0')}`,
    pay_frequency: 'biweekly',
    period_start: '2026-03-01',
    period_end: '2026-03-14',
    pay_date: '2026-03-20',
    status: 'draft',
    bank_account_id: 10,
    gross_cents: 400000,
    employee_deductions_cents: 80000,
    net_cents: 320000,
    employer_contributions_cents: 30000,
    updated: '2026-03-20 00:00:00.000Z',
    items: [line(22), line(23, { net_pay_cents: 250000 })],
    ...overrides,
  }
}

function cheque(overrides: Partial<PayrollChequeSummary> = {}): PayrollChequeSummary {
  return {
    id: 5,
    cheque_no: '1001',
    cheque_date: '2026-03-20',
    status: 'issued',
    payee_name: 'Ada Lovelace',
    amount_cents: 237000,
    ...overrides,
  }
}

function makeFake() {
  let runs: PayRunResult[] = [
    payRun(1),
    payRun(2, { status: 'posted' }),
    payRun(3, { status: 'voided' }),
  ]
  let cheques: PayrollChequeSummary[] = [cheque()]
  const listPayRuns = vi.fn(async (_slug: string, filter: { status?: string } = {}) => ({
    items: filter.status ? runs.filter((run) => run.status === filter.status) : runs,
    meta: { page: 1, per_page: 25, total: runs.length, total_pages: 1 },
  }))
  const listPayrollCheques = vi.fn(async () => ({ items: cheques }))
  const listPaySchedules = vi.fn(async () => ({
    items: [
      {
        id: 3,
        name: 'Biweekly',
        frequency: 'biweekly',
        periods_per_year: 26,
        anchor_period_end_date: '2026-01-02',
        default_pay_offset_days: 5,
        is_active: true,
      },
    ],
  }))
  const nextPayPeriod = vi.fn(async () => ({
    period_start: '2026-03-01',
    period_end: '2026-03-14',
    pay_date: '2026-03-19',
  }))
  const pullTimeEntries = vi.fn(async () => ({
    employees: 1,
    entries: 1,
    hours: 8,
    hourly_employees: 1,
    outside_period: 0,
    salaried_regular: 0,
    by_code: { regular: 8 },
  }))
  const getPayRun = vi.fn(async (_slug: string, id: number) => {
    const found = runs.find((item) => item.id === id)
    return found ?? payRun(id)
  })
  const createPayRun = vi.fn(async () => payRun(9))
  const recalculatePayRun = vi.fn(async (_slug: string, id: number) =>
    payRun(id, { status: 'calculated' }),
  )
  const postPayRun = vi.fn(async (_slug: string, id: number) =>
    payRun(id, { status: 'posted' }),
  )
  const voidPayRun = vi.fn(async (_slug: string, id: number) => {
    const result = payRun(id, { status: 'voided' })
    runs = runs.map((item) => (item.id === id ? result : item))
    return result
  })
  const voidPayrollCheque = vi.fn(async () => {
    cheques = cheques.map((item) => ({ ...item, status: 'voided' }))
  })
  const issuePayrollCheques = vi.fn(async () => {
    const issued = {
      id: 99,
      cheque_no: '9001',
      cheque_date: '2026-01-16',
      payee_name: 'Ada Lovelace',
      amount_cents: 100000,
      status: 'posted',
    }
    cheques = [issued, ...cheques]
    return { items: [issued] }
  })

  const payRunEarningTypes = vi.fn(async () => ({
    items: [
      { code: 'overtime', label: 'Overtime (1.5×)' },
      { code: 'bonus', label: 'Bonus' },
      { code: 'commission', label: 'Commission' },
    ],
  }))
  const listEmployeeProfiles = vi.fn(async () => ({
    items: [
      { contact_id: 22, pay_type: 'hourly', default_hours_per_period: '80' },
      { contact_id: 23, pay_type: 'salary', default_hours_per_period: '' },
    ],
  }))
  const api = {
    listPayRuns,
    payRunEarningTypes,
    listEmployeeProfiles,
    listPayrollCheques,
    listPaySchedules,
    nextPayPeriod,
    pullTimeEntries,
    getPayRun,
    createPayRun,
    recalculatePayRun,
    postPayRun,
    voidPayRun,
    voidPayrollCheque,
    issuePayrollCheques,
    saveEmployeePayrollProfile: vi.fn(),
    getEmployeeProfile: vi.fn(),
    listPayrollRecurringItems: vi.fn(),
    savePayrollRecurringItems: vi.fn(),
    listPayrollRemittances: vi.fn(),
    createPayrollRemittance: vi.fn(),
    voidPayrollRemittance: vi.fn(),
    getPayrollRemittancePreview: vi.fn(),
    getPayrollSlips: vi.fn(),
    setPayrollSlipsFinalized: vi.fn(),
    downloadPayrollSlipXml: vi.fn(),
    getPayrollROE: vi.fn(),
    downloadPayrollROEXml: vi.fn(),
    listTaxAgencies: vi.fn(),
    createTaxAgency: vi.fn(),
    listTaxCodes: vi.fn(),
    createTaxCode: vi.fn(),
    listTaxReturns: vi.fn(),
    createTaxReturn: vi.fn(),
    fileTaxReturn: vi.fn(),
    voidTaxReturn: vi.fn(),
  } as unknown as PayrollApi

  const accounts = { listAllAccounts: vi.fn(async () => ACCOUNTS) }
  const contacts = {
    listContacts: vi.fn(async () => ({
      items: [contact(22, 'Ada Lovelace'), contact(23, 'Grace Hopper')],
      next_after: null,
    })),
  }

  return {
    api,
    accounts,
    contacts,
    listPayRuns,
    listPayrollCheques,
    getPayRun,
    createPayRun,
    recalculatePayRun,
    postPayRun,
    voidPayRun,
    voidPayrollCheque,
    issuePayrollCheques,
  }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/pay-runs') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/payroll', name: 'payroll', component: { template: '<div />' } },
      { path: '/:company/pay-runs', name: 'pay-runs', component: PayRunsView },
      { path: '/:company/pay-runs/create', name: 'pay-runs-create', component: PayRunsView },
      { path: '/:company/pay-runs/:id', name: 'pay-runs-show', component: PayRunsView },
      { path: '/:company/pay-runs/:id/edit', name: 'pay-runs-edit', component: PayRunsView },
    ],
  })
  await router.push(path)
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(PayRunsView, {
    props: { api: fake.api, accounts: fake.accounts, contacts: fake.contacts },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('PayRunsView', () => {
  it('lists pay runs and payroll cheques with status and totals', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.listPayRuns).toHaveBeenCalledWith('acme', { status: undefined, page: 1, per_page: 25 })
    expect(fake.listPayrollCheques).toHaveBeenCalledWith('acme')

    const table = wrapper.get('[data-testid="pay-run-table"]').text()
    expect(table).toContain('PR-000001')
    expect(table).toContain('2026-03-01 – 2026-03-14')
    expect(wrapper.get('[data-testid="run-status-1"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="run-status-2"]').text()).toBe('Posted')
    expect(wrapper.get('[data-testid="run-status-3"]').text()).toBe('Void')
    expect(wrapper.get('[data-testid="run-gross-1"]').text()).toBe('$4,000.00')
    expect(wrapper.get('[data-testid="run-net-1"]').text()).toBe('$3,200.00')

    expect(wrapper.get('[data-testid="payroll-cheque-row-5"]').text()).toContain('Ada Lovelace')
    expect(wrapper.get('[data-testid="payroll-cheque-row-5"]').text()).toContain('2,370.00')
  })

  it('filters by status and voids a run and a cheque', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    const filter = wrapper.get('[data-testid="run-status-filter"]')
    expect(filter.findAll('option').map((option) => option.attributes('value'))).toEqual([
      '', 'draft', 'calculated', 'posted', 'paid', 'void',
    ])
    for (const status of ['calculated', 'paid']) {
      await filter.setValue(status)
      await flushPromises()
      expect(fake.listPayRuns).toHaveBeenLastCalledWith('acme', { status, page: 1, per_page: 25 })
    }
    await filter.setValue('posted')
    await flushPromises()
    expect(fake.listPayRuns).toHaveBeenLastCalledWith('acme', { status: 'posted', page: 1, per_page: 25 })
    expect(wrapper.find('[data-testid="pay-run-row-1"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="pay-run-row-2"]').exists()).toBe(true)

    await wrapper.get('[data-testid="run-status-filter"]').setValue('')
    await flushPromises()
    await wrapper.get('[data-testid="void-run-2"]').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(fake.voidPayRun).toHaveBeenCalledWith('acme', 2)
    expect(wrapper.get('[role="status"]').text()).toContain('PR-000002')

    await wrapper.get('[data-testid="void-cheque-5"]').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(fake.voidPayrollCheque).toHaveBeenCalledWith('acme', 5)
    expect(wrapper.get('[role="status"]').text()).toContain('Payroll check voided.')
  })

  it('creates a pay run from selected employees and opens the calculated preview', async () => {
    const fake = makeFake()
    const { wrapper, router } = await mountView(fake, '/acme/pay-runs/create')

    await wrapper.get('[data-testid="run-frequency"]').setValue('monthly')
    await wrapper.get('[data-testid="run-period-start"]').setValue('2026-04-01')
    await wrapper.get('[data-testid="run-period-end"]').setValue('2026-04-30')
    await wrapper.get('[data-testid="run-pay-date"]').setValue('2026-05-05')
    await wrapper.get('[data-testid="line-selected-0"]').setValue(true)
    await wrapper.get('[data-testid="line-hours-0"]').setValue('80')
    await wrapper.get('[data-testid="line-selected-1"]').setValue(true)
    await wrapper.get('[data-testid="line-pay-1"]').setValue('2000.00')
    await flushPromises()

    await wrapper.get('[data-testid="save-pay-run"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.createPayRun).toHaveBeenCalledWith('acme', {
      payroll_schedule_id: 3,
      bank_account_id: 10,
      pay_frequency: 'monthly',
      period_start: '2026-04-01',
      period_end: '2026-04-30',
      pay_date: '2026-05-05',
      items: [
        { contact_id: 22, hours: '80' },
        { contact_id: 23, regular_pay_cents: 200000 },
      ],
    })
    expect(router.currentRoute.value.name).toBe('pay-runs-show')
    expect(fake.getPayRun).toHaveBeenCalledWith('acme', 9)
    expect(wrapper.find('[data-testid="pay-run-detail"]').exists()).toBe(true)
  })

  it('names an archived employee on an existing run but does not offer them on a new one', async () => {
    const fake = makeFake()
    const listed = [contact(22, 'Ada Lovelace'), { ...contact(23, 'Grace Hopper'), active: false }]
    fake.contacts.listContacts.mockResolvedValue({ items: listed, next_after: null })
    const base = payRun(9)
    fake.getPayRun.mockResolvedValue({ ...base, items: base.items.map((line) => ({ ...line, contact_id: 23 })) })
    const shown = await mountView(fake, '/acme/pay-runs/9')
    expect(shown.wrapper.text()).toContain('Grace Hopper')
    const create = await mountView(fake, '/acme/pay-runs/create')
    expect(create.wrapper.text()).toContain('Ada Lovelace')
    expect(create.wrapper.text()).not.toContain('Grace Hopper')
  })

  it('adds a one-off earning to a selected employee line', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/pay-runs/create')

    await wrapper.get('[data-testid="run-frequency"]').setValue('biweekly')
    await wrapper.get('[data-testid="run-period-start"]').setValue('2026-04-01')
    await wrapper.get('[data-testid="run-period-end"]').setValue('2026-04-30')
    await wrapper.get('[data-testid="run-pay-date"]').setValue('2026-05-05')
    await wrapper.get('[data-testid="clear-all-employees"]').trigger('click')
    await wrapper.get('[data-testid="line-selected-0"]').setValue(true)
    await wrapper.get('[data-testid="add-earning-0"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="earning-code-0-0"]').setValue('bonus')
    await wrapper.get('[data-testid="earning-value-0-0"]').setValue('500.00')
    await flushPromises()

    await wrapper.get('[data-testid="save-pay-run"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.createPayRun).toHaveBeenCalledWith('acme', expect.objectContaining({
      items: [expect.objectContaining({
        contact_id: 22,
        manual_earnings: [{ code: 'bonus', calc_kind: 'amount', amount_cents: 50000 }],
      })],
    }))
  })

  it('reloads a stored run into the edit form and recalculates the same lines', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/pay-runs/1/edit')

    expect(wrapper.find('[data-testid="pay-run-form"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="line-hours-0"]').element as HTMLInputElement).value).toBe('80')

    await wrapper.get('[data-testid="save-pay-run"]').trigger('click')
    await flushPromises()
    await flushPromises()

    expect(fake.recalculatePayRun).toHaveBeenCalledWith('acme', 1, expect.objectContaining({
      pay_run_no: 'PR-000001',
      bank_account_id: 10,
      period_start: '2026-03-01',
      period_end: '2026-03-14',
      pay_date: '2026-03-20',
    }))
  })

  it('requires selected employees and valid dates before calculating', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/pay-runs/create')

    await wrapper.get('[data-testid="run-period-start"]').setValue('2026-04-01')
    await wrapper.get('[data-testid="run-period-end"]').setValue('2026-04-30')
    await wrapper.get('[data-testid="clear-all-employees"]').trigger('click')
    await wrapper.get('[data-testid="save-pay-run"]').trigger('click')
    await flushPromises()

    expect(fake.createPayRun).not.toHaveBeenCalled()
    expect(wrapper.get('[role="alert"]').text()).toContain('Add at least one employee')
  })

  it('previews calculated earnings and deductions, recalculates, posts and voids', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/pay-runs/1')

    const row = wrapper.get('[data-testid="run-line-row-22"]').text()
    expect(row).toContain('Ada Lovelace')
    expect(row).toContain('3,000.00')
    expect(row).toContain('120.00')
    expect(row).toContain('2,370.00')

    await wrapper.get('[data-testid="recalculate-run"]').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(fake.recalculatePayRun).toHaveBeenCalledWith(
      'acme',
      1,
      expect.objectContaining({
        pay_run_no: 'PR-000001',
        pay_frequency: 'biweekly',
        items: [
          { contact_id: 22, hours: '80', regular_pay_cents: 300000 },
          { contact_id: 23, hours: '80', regular_pay_cents: 300000 },
        ],
      }),
    )
    expect(wrapper.get('[role="status"]').text()).toContain('recalculated')

    await wrapper.get('[data-testid="post-run"]').trigger('click')
    expect(wrapper.find('[data-testid="post-run-form"]').exists()).toBe(true)
    await wrapper.get(`dialog[aria-label="${en.payrollPost}"]`).trigger('cancel')
    expect(wrapper.find('[data-testid="post-run-form"]').exists()).toBe(false)
    expect(fake.postPayRun).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="post-run"]').trigger('click')
    await wrapper.get('[data-testid="post-run-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.postPayRun).toHaveBeenCalledWith('acme', 1, {
      wages_expense_account_id: 0,
      net_pay_clearing_account_id: 0,
    })
    expect(wrapper.find('[data-testid="post-run-form"]').exists()).toBe(false)

    await wrapper.get('[data-testid="void-run"]').trigger('click')
    await flushPromises()
    await flushPromises()
    expect(fake.voidPayRun).toHaveBeenCalledWith('acme', 1)
    expect(wrapper.get('[role="status"]').text()).toContain('PR-000001')
  })

  it('shows only checks for the displayed pay run', async () => {
    const fake = makeFake()
    fake.listPayrollCheques.mockResolvedValueOnce({
      items: [
        { ...cheque(), pay_run_id: 2 },
        { ...cheque(), id: 6, pay_run_id: 1, payee_name: 'Other payroll run' },
      ],
    })
    const { wrapper } = await mountView(fake, '/acme/pay-runs/2')
    const rows = wrapper.get('[data-testid="payroll-cheque-table"]').findAll('tbody tr')
    expect(rows.map((row) => row.attributes('data-testid'))).toEqual(['payroll-cheque-row-5'])
    expect(rows[0].text()).not.toContain('Other payroll run')
  })

  it('writes cheques for a posted pay run from the chosen bank account', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/pay-runs/2')

    await wrapper.get('[data-testid="write-cheques"]').trigger('click')
    expect(wrapper.find('[data-testid="write-cheques-form"]').exists()).toBe(true)
    await wrapper.get(`dialog[aria-label="${en.payrollWriteCheques}"]`).trigger('cancel')
    expect(wrapper.find('[data-testid="write-cheques-form"]').exists()).toBe(false)
    expect(fake.issuePayrollCheques).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="write-cheques"]').trigger('click')
    await wrapper.get('[data-testid="starting-cheque-number"]').setValue('9001')
    await wrapper.get('[data-testid="cheque-bank-account"]').setValue('10')
    await wrapper.get('[data-testid="write-cheques-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.issuePayrollCheques).toHaveBeenCalledWith('acme', 2, {
      starting_cheque_number: 9001,
      bank_account_id: 10,
    })
    expect(wrapper.get('[role="status"]').text()).toContain('Checks written: 1.')
    expect(wrapper.find('[data-testid="write-cheques-form"]').exists()).toBe(false)
  })

  it.each(['calculated', 'paid', 'voided'] as const)('shows the void note only when the run is voided (%s)', async (status) => {
    const fake = makeFake()
    fake.getPayRun.mockResolvedValueOnce(payRun(1, { status }))
    const { wrapper } = await mountView(fake, '/acme/pay-runs/1')
    expect(wrapper.text().includes(en.payrollRunVoidedNote)).toBe(status === 'voided')
    wrapper.unmount()
  })

  it('shows the server message when an action conflicts', async () => {
    const fake = makeFake()
    fake.postPayRun.mockRejectedValueOnce(
      new PayrollApiError(409, 'The pay run was already posted.'),
    )
    const { wrapper } = await mountView(fake, '/acme/pay-runs/1')

    await wrapper.get('[data-testid="post-run"]').trigger('click')
    await wrapper.get('[data-testid="post-run-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(wrapper.get('[role="alert"]').text()).toContain('The pay run was already posted.')
    expect(wrapper.find('[data-testid="post-run-form"]').exists()).toBe(true)
  })
})
