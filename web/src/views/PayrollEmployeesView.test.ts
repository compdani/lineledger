// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ContactRecord } from '@/contacts/api'
import { en } from '@/i18n/en'
import {
  PayrollApiError,
  type EmployeePayrollProfileDetail,
  type PayrollApi,
  type PayrollRecurringItem,
} from '@/payroll/api'
import PayrollEmployeesView from './PayrollEmployeesView.vue'

afterEach(() => {
  vi.clearAllMocks()
})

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

function profile(overrides: Partial<EmployeePayrollProfileDetail> = {}): EmployeePayrollProfileDetail {
  return {
    id: 7,
    contact_id: 22,
    pay_frequency: 'monthly',
    pay_type: 'hourly',
    rate_cents: 3250,
    annual_salary_cents: 0,
    hourly_rate_cents: 3250,
    default_hours_per_period: '80',
    vacation_rate_bps: 600,
    has_tax_id: true,
    active: true,
    accrue_vacation: true,
    date_of_birth: '1990-05-01',
    hire_date: '2024-01-15',
    employee_id: 'EMP-22',
    job_title: 'Engineer',
    banked_overtime_enabled: false,
    banked_overtime_agreement_date: '',
    banked_overtime_multiplier_bp: null,
    approver_user_id: '',
    time_off_policies: [],
    ...overrides,
  }
}

function recurring(overrides: Partial<PayrollRecurringItem> = {}): PayrollRecurringItem {
  return {
    kind: 'deduction',
    code: 'union',
    name: 'Union dues',
    calc_type: 'fixed',
    calc_basis: '',
    amount_cents: 1000,
    percent_bp: 0,
    add_to_bases_only: false,
    subtract_from_salary: false,
    active: true,
    ...overrides,
  }
}

function makeFake(options: { hasProfile?: boolean } = {}) {
  const hasProfile = options.hasProfile ?? true
  const listEmployeeProfiles = vi.fn(async () => ({
    items: hasProfile ? [profile()] : [],
  }))
  const getEmployeeProfile = vi.fn(async () => {
    if (!hasProfile) {
      throw new PayrollApiError(404, "The employee doesn't have a payroll profile yet.")
    }
    return profile()
  })
  const listPayrollRecurringItems = vi.fn(async () => ({
    items: hasProfile ? [recurring()] : [],
  }))
  const saveEmployeePayrollProfile = vi.fn(async (_slug: string, _payload: Record<string, unknown>) => ({
    id: hasProfile ? 7 : 8,
    contact_id: 22,
    pay_frequency: 'monthly',
    pay_type: 'hourly',
    rate_cents: 3250,
    annual_salary_cents: 0,
    hourly_rate_cents: 3250,
    default_hours_per_period: '80',
    vacation_rate_bps: 600,
    has_tax_id: true,
    active: true,
  }))
  const savePayrollRecurringItems = vi.fn(async () => undefined)
  const payrollProfileOptions = vi.fn(async () => ({
    members: [{ user_id: 'user-1', name: 'Payroll Pat', email: 'pat@example.test' }],
    time_off_policies: [
      { id: 5, record_id: 'policyrecord0001', name: 'Vacation', code: 'vacation_hours', category: 'vacation', unit: 'hours', accrual_method: 'manual', rate_hours: '0.00', rate_bp: 0, annual_cap_hours: null, annual_cap_cents: null, carryover_max_hours: null, carryover_max_cents: null, paid: true, is_default: false, is_active: true },
    ],
    classes: [], locations: [], payroll_schedules: [], wage_expense_accounts: [],
    expense_accounts: [{ id: 40, code: '5000', name: 'Wages expense' }],
    liability_accounts: [{ id: 50, code: '2100', name: 'Payroll payable' }],
  }))

  const api = {
    listEmployeeProfiles,
    getEmployeeProfile,
    listPayrollRecurringItems,
    saveEmployeePayrollProfile,
    savePayrollRecurringItems,
    payrollProfileOptions,
    listPayRuns: vi.fn(),
    getPayRun: vi.fn(),
    createPayRun: vi.fn(),
    recalculatePayRun: vi.fn(),
    postPayRun: vi.fn(),
    voidPayRun: vi.fn(),
    listPayrollCheques: vi.fn(),
    voidPayrollCheque: vi.fn(),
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
    getCCASchedule: vi.fn(),
  } as unknown as PayrollApi

  const contacts = {
    listContacts: vi.fn(async (): Promise<{ items: ContactRecord[]; next_after: number | null }> => ({
      items: [contact(22, 'Ada Lovelace'), contact(23, 'Grace Hopper')],
      next_after: null,
    })),
    getContact: vi.fn(async (_slug: string, id: number) =>
      id === 22 ? contact(22, 'Ada Lovelace') : contact(23, 'Grace Hopper'),
    ),
  }

  return {
    api,
    contacts,
    listEmployeeProfiles,
    getEmployeeProfile,
    listPayrollRecurringItems,
    saveEmployeePayrollProfile,
    savePayrollRecurringItems,
    payrollProfileOptions,
  }
}

async function mountView(fake: ReturnType<typeof makeFake>, path = '/acme/payroll/employees') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/payroll', name: 'payroll', component: { template: '<div />' } },
      { path: '/:company/payroll/employees', name: 'payroll-employees', component: PayrollEmployeesView },
      {
        path: '/:company/payroll/employees/:contact/setup',
        name: 'payroll-employee-setup',
        component: PayrollEmployeesView,
      },
    ],
  })
  await router.push(path)
  await router.isReady()

  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(PayrollEmployeesView, {
    props: { api: fake.api, contacts: fake.contacts },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('PayrollEmployeesView', () => {
  it('lists employees with enrollment status, pay type and rate', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    expect(fake.listEmployeeProfiles).toHaveBeenCalledWith('acme')
    const row = wrapper.get('[data-testid="employee-row-22"]').text()
    expect(row).toContain('Ada Lovelace')
    expect(row).toContain('Enrolled')
    expect(row).toContain('Hourly')
    expect(row).toContain('32.50/hour')
    expect(wrapper.get('[data-testid="employee-row-23"]').text()).toContain('Not enrolled')
  })

  it('filters by search and by unenrolled employees', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake)

    await wrapper.get('[data-testid="only-unenrolled"]').setValue(true)
    expect(wrapper.find('[data-testid="employee-row-22"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="employee-row-23"]').exists()).toBe(true)

    await wrapper.get('[data-testid="only-unenrolled"]').setValue(false)
    await wrapper.get('[data-testid="employee-search"]').setValue('grace')
    expect(wrapper.find('[data-testid="employee-row-22"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="employee-row-23"]').exists()).toBe(true)
  })

  it('loads active employee pages with a legal limit and follows the cursor', async () => {
    const fake = makeFake()
    fake.contacts.listContacts
      .mockResolvedValueOnce({ items: [contact(22, 'Ada Lovelace')], next_after: 22 })
      .mockResolvedValueOnce({ items: [contact(24, 'Katherine Johnson')], next_after: null })
    const { wrapper } = await mountView(fake)

    expect(fake.contacts.listContacts).toHaveBeenNthCalledWith(1, 'acme', {
      role: 'employee',
      active: true,
      limit: 100,
    })
    expect(fake.contacts.listContacts).toHaveBeenNthCalledWith(2, 'acme', {
      role: 'employee',
      active: true,
      limit: 100,
      after: 22,
    })
    expect(wrapper.find('[data-testid="employee-row-22"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="employee-row-24"]').text()).toContain('Katherine Johnson')
  })

  it('loads a profile and recurring items, saves a tax ID without displaying it', async () => {
    const fake = makeFake()
    const { wrapper } = await mountView(fake, '/acme/payroll/employees/22/setup')

    expect(fake.getEmployeeProfile).toHaveBeenCalledWith('acme', 22)
    expect(fake.listPayrollRecurringItems).toHaveBeenCalledWith('acme', 22)
    expect((wrapper.get('[data-testid="profile-hourly-rate"]').element as HTMLInputElement).value).toBe(
      '32.50',
    )
    expect(
      (wrapper.get('[data-testid="recurring-name-0"]').element as HTMLInputElement).value,
    ).toBe('Union dues')

    await wrapper.get('[data-testid="profile-tax-id"]').setValue('TEST-ID-042')
    await wrapper.get('[data-testid="profile-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.saveEmployeePayrollProfile).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        contact_id: 22,
        pay_frequency: 'monthly',
        pay_type: 'hourly',
        rate_cents: 3250,
        vacation_rate_bps: 600,
        tax_id: 'TEST-ID-042',
        hire_date: '2024-01-15',
        employee_id: 'EMP-22',
        active: true,
      }),
    )
    expect(fake.savePayrollRecurringItems).toHaveBeenCalledWith('acme', 22, [
      expect.objectContaining({
        kind: 'deduction',
        code: 'union',
        name: 'Union dues',
        calc_type: 'fixed',
        amount_cents: 1000,
        active: true,
      }),
    ])

    expect((wrapper.get('[data-testid="profile-tax-id"]').element as HTMLInputElement).value).toBe('')
    expect(wrapper.get('[data-testid="profile-tax-id-on-file"]').text()).toContain('Tax ID on file')
    expect(wrapper.html()).not.toContain('TEST-ID-042')
  })

  it('starts a new profile and adds a recurring deduction', async () => {
    const fake = makeFake({ hasProfile: false })
    const { wrapper } = await mountView(fake, '/acme/payroll/employees/22/setup')

    expect(wrapper.find('[data-testid="recurring-empty"]').exists()).toBe(true)
    await wrapper.get('[data-testid="profile-pay-type"]').setValue('hourly')
    await flushPromises()
    expect((wrapper.get('[data-testid="profile-hourly-rate"]').element as HTMLInputElement).value).toBe('')

    await wrapper.get('[data-testid="profile-hourly-rate"]').setValue('4000.00')
    await wrapper.get('[data-testid="profile-vacation"]').setValue('4')
    await wrapper.get('[data-testid="add-recurring"]').trigger('click')
    await wrapper.get('[data-testid="recurring-kind-0"]').setValue('deduction')
    await wrapper.get('[data-testid="recurring-code-0"]').setValue('parking')
    await wrapper.get('[data-testid="recurring-name-0"]').setValue('Parking')
    await wrapper.get('[data-testid="recurring-calc-0"]').setValue('percent_of_gross')
    await flushPromises()
    await wrapper.get('[data-testid="recurring-percent-0"]').setValue('2.5')
    await wrapper.get('[data-testid="profile-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    const payload = fake.saveEmployeePayrollProfile.mock.calls[0][1]
    expect(payload).toMatchObject({ contact_id: 22, rate_cents: 400000 })
    expect(payload).not.toHaveProperty('tax_id')
    expect(fake.savePayrollRecurringItems).toHaveBeenCalledWith('acme', 22, [
      expect.objectContaining({
        kind: 'deduction',
        code: 'parking',
        name: 'Parking',
        calc_type: 'percent_of_gross',
        percent_bp: 250,
      }),
    ])
  })

  it('saves the designated approver and explicit policy assignments with their opening balances', async () => {
    const fake = makeFake()
    fake.getEmployeeProfile.mockResolvedValueOnce(
      profile({
        approver_user_id: 'user-1',
        time_off_policies: [
          { time_off_policy_id: 5, name: 'Vacation', unit: 'hours', opening_balance: '12.5' },
        ],
      }),
    )
    const { wrapper } = await mountView(fake, '/acme/payroll/employees/22/setup')
    expect(fake.payrollProfileOptions).toHaveBeenCalledWith('acme')
    expect((wrapper.get('[data-testid="profile-approver"]').element as HTMLSelectElement).value).toBe('user-1')
    expect((wrapper.get('[data-testid="policy-select-0"]').element as HTMLSelectElement).value).toBe('5')
    expect((wrapper.get('[data-testid="policy-opening-0"]').element as HTMLInputElement).value).toBe('12.5')

    await wrapper.get('[data-testid="profile-approver"]').setValue('')
    await wrapper.get('[data-testid="policy-opening-0"]').setValue('15')
    await wrapper.get('[data-testid="add-policy"]').trigger('click')
    await wrapper.get('[data-testid="policy-select-1"]').setValue('5')
    await wrapper.get('[data-testid="policy-opening-1"]').setValue('2.25')
    await wrapper.get('[data-testid="profile-form"]').trigger('submit')
    await flushPromises()
    await flushPromises()

    expect(fake.saveEmployeePayrollProfile).toHaveBeenCalledWith(
      'acme',
      expect.objectContaining({
        approver_user_id: '',
        time_off_policies: [
          { time_off_policy_id: 5, opening_balance: '15' },
          { time_off_policy_id: 5, opening_balance: '2.25' },
        ],
      }),
    )
  })
})
