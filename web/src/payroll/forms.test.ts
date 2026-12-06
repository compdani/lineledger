import { describe, expect, it } from 'vitest'
import type {
  EmployeePayrollProfileDetail,
  PayRunResult,
  PayrollRecurringItem,
  PayrollSchedule,
  TimeEntry,
  TimeOffPolicy,
  TimeOffRequest,
} from './api'
import {
  employeeProfileFormValues,
  employeeProfilePayload,
  payRunWritePayloadFromDetail,
  payrollSchedulePayload,
  payrollSettingsPayload,
  recurringPayload,
  recurringRowFromApi,
  timeEntryPayload,
  timeOffPolicyPayload,
  timeOffPolicyFormValues,
  timeOffRequestFormPayload,
  timeOffRequestPayload,
} from './forms'

// These values are also the body the Go round-trip tests send. The builders are
// what the Vue screens call, so a test here proves the server test is not
// exercising a hand-written payload the form never produces.

const profileDetail: EmployeePayrollProfileDetail = {
  id: 41,
  contact_id: 7001,
  pay_frequency: 'biweekly',
  pay_type: 'salary',
  rate_cents: 7800000,
  annual_salary_cents: 7800000,
  hourly_rate_cents: 0,
  default_hours_per_period: '80',
  vacation_rate_bps: 400,
  has_tax_id: true,
  active: true,
  accrue_vacation: true,
  date_of_birth: '1990-05-01',
  hire_date: '2024-01-15',
  termination_date: '2026-06-01',
  class_id: 71,
  location_id: 72,
  payroll_schedule_id: 73,
  wage_expense_account_id: 40,
  employee_id: 'EMP-7001',
  job_title: 'Machinist',
  banked_overtime_enabled: true,
  banked_overtime_agreement_date: '2026-01-02',
  banked_overtime_multiplier_bp: 15000,
  approver_user_id: 'member-user-1',
  time_off_policies: [
    { time_off_policy_id: 5, name: 'Vacation', unit: 'hours', opening_balance: '12.5', effective_date: '2026-01-01', rate_override: '3.25' },
    { time_off_policy_id: 6, name: 'Sick', unit: 'hours', accrual_method: 'per_hour_worked', opening_balance: '0', rate_override: '250' },
    { time_off_policy_id: 7, name: 'Vacation pay', unit: 'dollars', opening_balance: '15', rate_override: '400' },
  ],
}

describe('employee profile payload', () => {
  it('sends exactly the loaded profile back unchanged', () => {
    const values = { ...employeeProfileFormValues(profileDetail), taxId: '' }
    expect(values.policyRows.map((row) => row.rate_override)).toEqual(['3.25', '2.50', '4.00'])
    expect(employeeProfilePayload(values)).toEqual({
      contact_id: 7001,
      pay_frequency: 'biweekly',
      pay_type: 'salary',
      rate_cents: 7800000,
      annual_salary_cents: 7800000,
      hourly_rate_cents: null,
      default_hours_per_period: '80',
      vacation_rate_bps: 400,
      active: true,
      accrue_vacation: true,
      date_of_birth: '1990-05-01',
      hire_date: '2024-01-15',
      termination_date: '2026-06-01',
      class_id: 71,
      location_id: 72,
      payroll_schedule_id: 73,
      wage_expense_account_id: 40,
      employee_id: 'EMP-7001',
      job_title: 'Machinist',
      banked_overtime_enabled: true,
      banked_overtime_agreement_date: '2026-01-02',
      banked_overtime_multiplier_bp: 15000,
      approver_user_id: 'member-user-1',
      time_off_policies: [
        { time_off_policy_id: 5, opening_balance: '12.5', effective_date: '2026-01-01', rate_override: '3.25' },
        { time_off_policy_id: 6, opening_balance: '0', rate_override: '250' },
        { time_off_policy_id: 7, opening_balance: '15', rate_override: '400' },
      ],
    })
  })

  it('clears the amount that does not match the pay basis', () => {
    const values = {
      ...employeeProfileFormValues(profileDetail),
      payType: 'hourly' as const,
      hourlyRate: '32.50',
      taxId: '',
    }
    const payload = employeeProfilePayload(values)
    expect(payload?.rate_cents).toBe(3250)
    expect(payload?.hourly_rate_cents).toBe(3250)
    expect(payload?.annual_salary_cents).toBeNull()
  })
})

const recurringItems: PayrollRecurringItem[] = [
  {
    kind: 'earning',
    type: 'bonus',
    code: 'bonus',
    name: 'Annual bonus',
    calc_type: 'fixed',
    amount_cents: 50000,
    percent_bp: 0,
    annual_maximum_cents: null,
    taxable: null,
    pre_tax: null,
    taxable_federal: true,
    taxable_provincial: true,
    pre_tax_federal: false,
    pre_tax_provincial: false,
    add_to_net_pay_only: false,
    add_to_bases_only: false,
    subtract_from_salary: false,
    expense_account_id: 40,
    active: true,
  },
  {
    kind: 'deduction',
    type: 'pension',
    code: 'pension',
    name: 'Pension',
    calc_type: 'percent_of_gross',
    amount_cents: 0,
    percent_bp: 250,
    annual_maximum_cents: 600000,
    taxable: null,
    pre_tax: null,
    taxable_federal: null,
    taxable_provincial: null,
    pre_tax_federal: true,
    pre_tax_provincial: true,
    add_to_net_pay_only: null,
    add_to_bases_only: false,
    subtract_from_salary: false,
    liability_account_id: 50,
    active: true,
  },
  {
    kind: 'accrual',
    code: 'vacation_accrual',
    name: 'Vacation accrual',
    calc_type: 'fixed',
    calc_basis: 'percent_of_earnings',
    amount_cents: 0,
    percent_bp: 400,
    annual_maximum_cents: null,
    taxable: null,
    pre_tax: null,
    taxable_federal: null,
    taxable_provincial: null,
    pre_tax_federal: null,
    pre_tax_provincial: null,
    add_to_net_pay_only: null,
    add_to_bases_only: false,
    subtract_from_salary: false,
    liability_account_id: 50,
    active: true,
  },
]

describe('payroll recurring items payload', () => {
  it('sends every loaded field back unchanged', () => {
    const rows = recurringItems.map(recurringRowFromApi)
    expect(recurringPayload(rows)).toEqual(recurringItems)
  })
})

const payRunDetail: PayRunResult = {
  id: 51,
  pay_run_no: 'PR-000051',
  pay_frequency: 'biweekly',
  payroll_schedule_id: 3,
  bank_account_id: 1010,
  period_start: '2026-03-01',
  period_end: '2026-03-14',
  pay_date: '2026-03-20',
  status: 'calculated',
  gross_cents: 280000,
  employee_deductions_cents: 20000,
  net_cents: 260000,
  employer_contributions_cents: 10000,
  updated: '2026-03-20 00:00:00.000Z',
  items: [
    {
      id: 61,
      contact_id: 7001,
      pay_basis: 'hourly',
      default_hours_per_period: '80',
      hours: '80',
      regular_pay_cents: 200000,
      vacation_pay_cents: 8000,
      gross_cents: 280000,
      tax_withheld_cents: 20000,
      employee_deductions_cents: 20000,
      employer_tax_cents: 10000,
      employer_contributions_cents: 10000,
      net_pay_cents: 260000,
      manual_earnings: [
        {
          code: 'overtime',
          name: 'Overtime (1.5×)',
          calc_kind: 'hours',
          hours: '4',
          multiplier_bp: 15000,
          amount_cents: 30000,
        },
        {
          code: 'bonus',
          name: 'Bonus',
          calc_kind: 'amount',
          amount_cents: 50000,
        },
        {
          code: 'stat_holiday',
          name: 'Stat holiday pay',
          calc_kind: 'hours',
          hours: '8',
          source: 'time_entries',
        },
      ],
    },
  ],
}

describe('pay run payload', () => {
  it('sends the loaded run back without the pulled rows', () => {
    expect(payRunWritePayloadFromDetail(payRunDetail)).toEqual({
      pay_run_no: 'PR-000051',
      payroll_schedule_id: 3,
      bank_account_id: 1010,
      pay_frequency: 'biweekly',
      period_start: '2026-03-01',
      period_end: '2026-03-14',
      pay_date: '2026-03-20',
      items: [
        {
          contact_id: 7001,
          hours: '80',
          regular_pay_cents: 200000,
          manual_earnings: [
            {
              code: 'overtime',
              name: 'Overtime (1.5×)',
              calc_kind: 'hours',
              hours: '4',
              multiplier_bp: 15000,
              amount_cents: 30000,
            },
            {
              code: 'bonus',
              name: 'Bonus',
              calc_kind: 'amount',
              amount_cents: 50000,
            },
          ],
        },
      ],
    })
  })
})

const schedule: PayrollSchedule = {
  id: 3,
  record_id: 'schedule-record-3',
  name: 'Biweekly',
  frequency: 'biweekly',
  periods_per_year: 26,
  anchor_period_end_date: '2026-01-02',
  default_pay_offset_days: 5,
  is_active: true,
}

describe('schedule payload', () => {
  it('sends the loaded schedule back unchanged', () => {
    expect(payrollSchedulePayload(schedule)).toEqual({
      id: 3,
      name: 'Biweekly',
      frequency: 'biweekly',
      anchor_period_end_date: '2026-01-02',
      default_pay_offset_days: 5,
      is_active: true,
    })
  })
})

const timeEntry: TimeEntry = {
  id: 71,
  contact_id: 7001,
  date_worked: '2026-03-02',
  hours: '8.00',
  pay_code: 'regular',
  pay_code_label: 'Regular pay',
  description: 'Shop floor',
  billable: true,
  customer_id: 7002,
  item_id: 81,
  billable_rate_cents: 12500,
  class_id: 91,
  location_id: 92,
  status: 'approved',
  pay_run_id: null,
  invoice_id: null,
  time_off_request_id: null,
}

describe('time entry payload', () => {
  it('sends the loaded entry back unchanged', () => {
    expect(timeEntryPayload(timeEntry)).toEqual({
      id: 71,
      contact_id: 7001,
      date_worked: '2026-03-02',
      hours: '8.00',
      pay_code: 'regular',
      description: 'Shop floor',
      billable: true,
      customer_id: 7002,
      item_id: 81,
      billable_rate_cents: 12500,
      class_id: 91,
      location_id: 92,
    })
  })
})

const policy: TimeOffPolicy = {
  id: 5,
  record_id: 'policy-record-5',
  name: 'Vacation',
  code: 'vacation',
  category: 'vacation',
  unit: 'hours',
  accrual_method: 'per_pay_period',
  rate_hours: '3.08',
  rate_bp: 0,
  annual_cap_hours: '120.00',
  annual_cap_cents: null,
  carryover_max_hours: '40.00',
  carryover_max_cents: null,
  paid: true,
  is_default: true,
  is_active: true,
}

describe('time-off policy payload', () => {
  it('sends the loaded policy back unchanged', () => {
    const values = timeOffPolicyFormValues(policy)
    expect(timeOffPolicyPayload(values, policy.id)).toEqual({
      id: 5,
      name: 'Vacation',
      code: 'vacation',
      category: 'vacation',
      unit: 'hours',
      accrual_method: 'per_pay_period',
      rate_hours: '3.08',
      rate_bp: 0,
      annual_cap_hours: '120.00',
      annual_cap_cents: null,
      carryover_max_hours: '40.00',
      carryover_max_cents: null,
      paid: true,
      is_default: true,
      is_active: true,
    })
  })

  it('keeps a dollar policy exact', () => {
    const dollar = {
      ...policy,
      unit: 'dollars' as const,
      accrual_method: 'manual' as const,
      rate_hours: '0.00',
      rate_bp: 1250,
      annual_cap_hours: null,
      annual_cap_cents: 50000,
      carryover_max_hours: null,
      carryover_max_cents: 10000,
    }
    expect(timeOffPolicyPayload(timeOffPolicyFormValues(dollar), dollar.id)).toMatchObject({
      rate_hours: '0',
      rate_bp: 1250,
      annual_cap_cents: 50000,
      carryover_max_cents: 10000,
      annual_cap_hours: null,
      carryover_max_hours: null,
    })
  })
})

const timeOffRequest: TimeOffRequest = {
  id: 101,
  contact_id: 7001,
  employee_name: 'Ada',
  time_off_policy_id: 5,
  policy_name: 'Vacation',
  start_date: '2026-04-01',
  end_date: '2026-04-03',
  hours_per_day: '8.00',
  total_hours: '24.00',
  employee_note: 'Family trip',
  status: 'pending',
  manager_decided_by_name: '',
  manager_decided_at: '',
  manager_note: '',
  decided_by_name: '',
  decided_at: '',
  decision_note: '',
}

describe('time-off request payload', () => {
  it('sends the loaded request back unchanged', () => {
    expect(timeOffRequestPayload(timeOffRequest)).toEqual({
      id: 101,
      contact_id: 7001,
      time_off_policy_id: 5,
      start_date: '2026-04-01',
      end_date: '2026-04-03',
      hours_per_day: '8.00',
      note: 'Family trip',
    })
  })

  it('maps the create form to the same shape', () => {
    expect(
      timeOffRequestFormPayload({
        contact_id: 7001,
        time_off_policy_id: 5,
        start_date: '2026-04-01',
        end_date: '2026-04-03',
        hours_per_day: '8',
        note: 'Family trip',
      }),
    ).toEqual({
      contact_id: 7001,
      time_off_policy_id: 5,
      start_date: '2026-04-01',
      end_date: '2026-04-03',
      hours_per_day: '8',
      note: 'Family trip',
    })
  })
})

describe('payroll settings payload', () => {
  it('sends the loaded settings back unchanged', () => {
    expect(
      payrollSettingsPayload({
        standardAnnualHours: '2080',
        overtimeThreshold: '44.00',
        bankedLiability: true,
        portalTeamCalendar: false,
        contactName: 'Pat Payroll',
        contactEmail: 'payroll@example.test',
        contactPhone: '613-555-0101 ext. 22',
        workLocation: 'Main plant',
      }),
    ).toEqual({
      standard_annual_hours: 2080,
      overtime_weekly_threshold_hours: '44.00',
      banked_overtime_liability: true,
      portal_team_calendar: false,
      payroll_contact_name: 'Pat Payroll',
      payroll_contact_email: 'payroll@example.test',
      payroll_contact_phone: '613-555-0101 ext. 22',
      payroll_work_location: 'Main plant',
    })
  })
})
