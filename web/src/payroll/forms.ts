import { parseDecimalToCents } from '@/accounting/api'
import type {
  EmployeePayrollProfileDetail,
  EmployeePayrollProfileWritePayload,
  PayRunItemResult,
  PayRunResult,
  PayRunWritePayload,
  PayrollRecurringItem,
  PayrollScheduleWritePayload,
  PayFrequency,
  PayType,
  TimeEntry,
  TimeEntryWritePayload,
  TimeOffAccrualMethod,
  TimeOffPolicy,
  TimeOffPolicyWritePayload,
  TimeOffUnit,
  TimeOffRequest,
  TimeOffRequestWritePayload,
} from './api'

/**
 * Pure payload builders shared by the payroll screens and their Vitest tests.
 * A form that opens a stored record and saves it unchanged must send exactly
 * the loaded values: these builders never invent a default for a stored field
 * and never drop one the server returned.
 */

export interface RecurringFormRow {
  kind: 'earning' | 'deduction' | 'contribution' | 'accrual'
  type: string
  code: string
  name: string
  calcType: string
  calcBasis: string
  amount: string
  percent: string
  annualMaximum: string
  expenseAccountId: string
  liabilityAccountId: string
  active: boolean
  taxable: boolean | null
  preTax: boolean | null
  taxableFederal: boolean | null
  taxableProvincial: boolean | null
  preTaxFederal: boolean | null
  preTaxProvincial: boolean | null
  addToNetPayOnly: boolean | null
  basesOnly: boolean
  subtractFromSalary: boolean
}

export function centsToDecimal(cents: number | null | undefined): string {
  if (cents === null || cents === undefined) {
    return ''
  }
  return (cents / 100).toFixed(2)
}

export function recurringRowFromApi(item: PayrollRecurringItem): RecurringFormRow {
  return {
    kind: item.kind,
    type: item.type ?? '',
    code: item.code,
    name: item.name,
    calcType: item.calc_type ?? 'fixed',
    calcBasis: item.calc_basis ?? '',
    amount: centsToDecimal(item.amount_cents),
    percent: item.percent_bp ? String(item.percent_bp / 100) : '',
    annualMaximum: centsToDecimal(item.annual_maximum_cents ?? null),
    expenseAccountId: item.expense_account_id ? String(item.expense_account_id) : '',
    liabilityAccountId: item.liability_account_id ? String(item.liability_account_id) : '',
    active: item.active,
    taxable: item.taxable ?? null,
    preTax: item.pre_tax ?? null,
    taxableFederal: item.taxable_federal ?? null,
    taxableProvincial: item.taxable_provincial ?? null,
    preTaxFederal: item.pre_tax_federal ?? null,
    preTaxProvincial: item.pre_tax_provincial ?? null,
    addToNetPayOnly: item.add_to_net_pay_only ?? null,
    basesOnly: item.add_to_bases_only,
    subtractFromSalary: item.subtract_from_salary,
  }
}

export function recurringPayload(rows: RecurringFormRow[]): PayrollRecurringItem[] | null {
  const items: PayrollRecurringItem[] = []
  for (const row of rows) {
    const code = row.code.trim().toLowerCase()
    if (!/^[a-z0-9][a-z0-9_-]{0,39}$/.test(code)) {
      return null
    }
    const name = row.name.trim()
    if (!name) {
      return null
    }
    const isAccrual = row.kind === 'accrual'
    const percentBasis = isAccrual && (row.calcBasis === 'percent_of_earnings' || row.calcBasis === 'percent_of_hours')
    const usePercent = isAccrual ? percentBasis : row.calcType === 'percent_of_gross'
    const amountCents = !usePercent && row.amount.trim() ? parseDecimalToCents(row.amount) : null
    const percent = usePercent && row.percent.trim() ? Math.round(Number(row.percent) * 100) : null
    if (!usePercent && row.amount.trim() && (amountCents === null || amountCents < 0)) {
      return null
    }
    if (usePercent && (percent === null || !Number.isFinite(percent) || percent < 0 || percent > 100000)) {
      return null
    }
    const annualMaximum = row.annualMaximum.trim() ? parseDecimalToCents(row.annualMaximum) : null
    if (row.annualMaximum.trim() && (annualMaximum === null || annualMaximum < 0)) {
      return null
    }
    const item: PayrollRecurringItem = {
      kind: row.kind,
      code,
      name,
      amount_cents: amountCents ?? 0,
      percent_bp: percent ?? 0,
      add_to_bases_only: row.basesOnly,
      subtract_from_salary: row.subtractFromSalary,
      active: row.active,
      annual_maximum_cents: annualMaximum,
      taxable: row.taxable,
      pre_tax: row.preTax,
      taxable_federal: row.taxableFederal,
      taxable_provincial: row.taxableProvincial,
      pre_tax_federal: row.preTaxFederal,
      pre_tax_provincial: row.preTaxProvincial,
      add_to_net_pay_only: row.addToNetPayOnly,
    }
    if (row.type.trim()) {
      item.type = row.type.trim()
    }
    if (isAccrual) {
      item.calc_basis = row.calcBasis
      item.calc_type = row.calcType
    } else {
      item.calc_type = row.calcType === 'percent_of_gross' ? 'percent_of_gross' : 'fixed'
    }
    if (row.expenseAccountId) {
      item.expense_account_id = Number(row.expenseAccountId)
    }
    if (row.liabilityAccountId) {
      item.liability_account_id = Number(row.liabilityAccountId)
    }
    items.push(item)
  }
  return items
}

export interface PolicyAssignmentFormRow {
  time_off_policy_id: string
  opening_balance: string
  effective_date: string
  rate_override: string
  percentage: boolean
}

export interface EmployeeProfileFormValues {
  contactId: number
  payFrequency: PayFrequency
  payType: PayType
  annualSalary: string
  hourlyRate: string
  defaultHours: string
  vacationRate: string
  accrueVacation: boolean
  active: boolean
  dateOfBirth: string
  hireDate: string
  terminationDate: string
  classId: number | null
  locationId: number | null
  scheduleId: number | null
  wageAccountId: number | null
  employeeId: string
  jobTitle: string
  bankedOvertimeEnabled: boolean
  bankedOvertimeAgreementDate: string
  bankedOvertimeMultiplierBp: number | null
  approverUserId: string
  taxId: string
  policyRows: PolicyAssignmentFormRow[]
}

/**
 * Laravel stores only the amount matching pay_basis. Both keys are sent so the
 * server can tell "cleared" from "not part of this form".
 */
export function employeeProfilePayload(
  values: EmployeeProfileFormValues,
): EmployeePayrollProfileWritePayload | null {
  const annual = values.annualSalary.trim() ? parseDecimalToCents(values.annualSalary) : null
  const hourly = values.hourlyRate.trim() ? parseDecimalToCents(values.hourlyRate) : null
  if ((values.payType === 'salary' && annual === null) || (values.payType === 'hourly' && hourly === null)) {
    return null
  }
  const vacation = parseDecimalToCents(values.vacationRate)
  if (vacation === null || vacation < 0 || vacation > 10000) {
    return null
  }
  const policies: NonNullable<EmployeePayrollProfileWritePayload['time_off_policies']> = []
  for (const row of values.policyRows) {
    if (!row.time_off_policy_id) continue
    const raw = row.rate_override.trim()
    const override = raw && row.percentage ? parseDecimalToCents(raw) : raw
    if (override === null || (typeof override === 'number' && override < 0)) return null
    policies.push({
      time_off_policy_id: Number(row.time_off_policy_id),
      opening_balance: row.opening_balance.trim() || '0',
      ...(row.effective_date ? { effective_date: row.effective_date } : {}),
      ...(raw ? { rate_override: String(override) } : {}),
    })
  }
  const rate = values.payType === 'salary' ? (annual ?? 0) : values.payType === 'hourly' ? (hourly ?? 0) : 0
  return {
    contact_id: values.contactId,
    pay_frequency: values.payFrequency,
    pay_type: values.payType,
    rate_cents: rate,
    annual_salary_cents: values.payType === 'salary' ? annual : null,
    hourly_rate_cents: values.payType === 'hourly' ? hourly : null,
    default_hours_per_period: values.defaultHours.trim(),
    vacation_rate_bps: vacation,
    ...(values.taxId.trim() ? { tax_id: values.taxId.trim() } : {}),
    active: values.active,
    accrue_vacation: values.accrueVacation,
    date_of_birth: values.dateOfBirth.trim(),
    hire_date: values.hireDate.trim(),
    ...(values.terminationDate ? { termination_date: values.terminationDate } : {}),
    ...(values.classId ? { class_id: values.classId } : {}),
    ...(values.locationId ? { location_id: values.locationId } : {}),
    ...(values.scheduleId ? { payroll_schedule_id: values.scheduleId } : {}),
    ...(values.wageAccountId ? { wage_expense_account_id: values.wageAccountId } : {}),
    employee_id: values.employeeId.trim(),
    job_title: values.jobTitle.trim(),
    banked_overtime_enabled: values.bankedOvertimeEnabled,
    banked_overtime_agreement_date: values.bankedOvertimeAgreementDate.trim(),
    banked_overtime_multiplier_bp: values.bankedOvertimeMultiplierBp,
    approver_user_id: values.approverUserId,
    time_off_policies: policies,
  }
}

export function employeeProfileFormValues(profile: EmployeePayrollProfileDetail): Omit<EmployeeProfileFormValues, 'taxId'> {
  return {
    contactId: profile.contact_id,
    payFrequency: profile.pay_frequency as PayFrequency,
    payType: (profile.pay_type === 'hourly' ? 'hourly' : profile.pay_type === 'commission' ? 'commission' : 'salary') as PayType,
    annualSalary: centsToDecimal(profile.annual_salary_cents),
    hourlyRate: centsToDecimal(profile.hourly_rate_cents),
    defaultHours: profile.default_hours_per_period ?? '',
    vacationRate: (profile.vacation_rate_bps / 100).toFixed(2),
    accrueVacation: profile.accrue_vacation,
    active: profile.active,
    dateOfBirth: profile.date_of_birth ?? '',
    hireDate: profile.hire_date ?? '',
    terminationDate: profile.termination_date ?? '',
    classId: profile.class_id ?? null,
    locationId: profile.location_id ?? null,
    scheduleId: profile.payroll_schedule_id ?? null,
    wageAccountId: profile.wage_expense_account_id ?? null,
    employeeId: profile.employee_id ?? '',
    jobTitle: profile.job_title ?? '',
    bankedOvertimeEnabled: profile.banked_overtime_enabled,
    bankedOvertimeAgreementDate: profile.banked_overtime_agreement_date ?? '',
    bankedOvertimeMultiplierBp: profile.banked_overtime_multiplier_bp ?? null,
    approverUserId: profile.approver_user_id ?? '',
    policyRows: (profile.time_off_policies ?? []).map((assignment) => {
      const percentage = assignment.unit === 'dollars' || assignment.accrual_method === 'per_hour_worked'
      const override = assignment.rate_override ?? ''
      return {
        time_off_policy_id: String(assignment.time_off_policy_id),
        opening_balance: assignment.opening_balance,
        effective_date: assignment.effective_date ?? '',
        rate_override: override && percentage ? centsToDecimal(Number(override)) : override,
        percentage,
      }
    }),
  }
}

function payRunLine(item: PayRunItemResult) {
  const line: {
    contact_id: number
    hours?: string
    regular_pay_cents?: number
    manual_earnings?: {
      code: string
      name?: string
      calc_kind?: string
      hours?: string
      multiplier_bp?: number
      amount_cents?: number
      expense_account_id?: number
    }[]
  } = { contact_id: item.contact_id }
  if (item.hours) {
    line.hours = item.hours
  }
  if (item.regular_pay_cents) {
    line.regular_pay_cents = item.regular_pay_cents
  }
  const operatorEarnings = (item.manual_earnings ?? [])
    .filter((earning) => earning.source !== 'time_entries')
    .map((earning) => ({
      code: earning.code,
      name: earning.name,
      calc_kind: earning.calc_kind,
      hours: earning.hours,
      multiplier_bp: earning.multiplier_bp,
      amount_cents: earning.amount_cents,
      expense_account_id: earning.expense_account_id,
    }))
  if (operatorEarnings.length > 0) {
    line.manual_earnings = operatorEarnings
  }
  return line
}

/** The edit form's payload: exactly the loaded run, operator lines only. */
export function payRunWritePayloadFromDetail(detail: PayRunResult): PayRunWritePayload {
  return {
    pay_run_no: detail.pay_run_no,
    ...(detail.payroll_schedule_id ? { payroll_schedule_id: detail.payroll_schedule_id } : {}),
    ...(detail.bank_account_id ? { bank_account_id: detail.bank_account_id } : {}),
    pay_frequency: detail.pay_frequency as PayFrequency,
    period_start: detail.period_start,
    period_end: detail.period_end,
    pay_date: detail.pay_date,
    items: detail.items.map(payRunLine),
  }
}

export function payrollSchedulePayload(schedule: {
  id?: number
  name: string
  frequency: string
  anchor_period_end_date: string
  default_pay_offset_days: number
  is_active: boolean
}): PayrollScheduleWritePayload {
  return {
    ...(schedule.id ? { id: schedule.id } : {}),
    name: schedule.name,
    frequency: schedule.frequency as PayFrequency,
    anchor_period_end_date: schedule.anchor_period_end_date,
    default_pay_offset_days: schedule.default_pay_offset_days,
    is_active: schedule.is_active,
  }
}

export function timeEntryPayload(entry: TimeEntry): TimeEntryWritePayload {
  return {
    id: entry.id,
    contact_id: entry.contact_id,
    date_worked: entry.date_worked,
    hours: entry.hours,
    pay_code: entry.pay_code,
    description: entry.description,
    billable: entry.billable,
    customer_id: entry.billable ? entry.customer_id : null,
    item_id: entry.billable ? entry.item_id : null,
    billable_rate_cents: entry.billable ? entry.billable_rate_cents : null,
    class_id: entry.class_id,
    location_id: entry.location_id,
  }
}

export function timeEntryFormPayload(values: {
  id?: number
  contact_id: number
  date_worked: string
  hours: string
  pay_code: string
  description: string
  billable: boolean
  customer_id: number | null
  item_id: number | null
  billable_rate_cents: number | null
  class_id: number | null
  location_id: number | null
}): TimeEntryWritePayload {
  return {
    ...(values.id ? { id: values.id } : {}),
    contact_id: values.contact_id,
    date_worked: values.date_worked,
    hours: values.hours,
    pay_code: values.pay_code,
    description: values.description,
    billable: values.billable,
    customer_id: values.billable ? values.customer_id : null,
    item_id: values.billable ? values.item_id : null,
    billable_rate_cents: values.billable ? values.billable_rate_cents : null,
    class_id: values.class_id,
    location_id: values.location_id,
  }
}

export interface TimeOffPolicyFormValues {
  name: string
  code: string
  category: string
  unit: 'hours' | 'dollars' | (string & {})
  accrualMethod: string
  rate: string
  annualCap: string
  carryover: string
  paid: boolean
  isDefault: boolean
  isActive: boolean
}

/** Builds the same resolved rate/cap shapes the Laravel form saves. */
export function timeOffPolicyPayload(
  values: TimeOffPolicyFormValues,
  id?: number,
): TimeOffPolicyWritePayload | null {
  const rate = Number(values.rate || 0)
  if (!Number.isFinite(rate) || rate < 0) {
    return null
  }
  const isDollar = values.unit === 'dollars'
  let rateHours = '0'
  let rateBp = 0
  if (isDollar) {
    const cents = parseDecimalToCents(values.rate || '0')
    if (cents === null) return null
    rateBp = cents
  } else if (values.accrualMethod === 'per_hour_worked') {
    rateBp = Math.round(rate * 10000)
  } else {
    rateHours = values.rate.trim() || '0'
  }
  const cap = values.annualCap.trim()
  const carry = values.carryover.trim()
  let capHours: string | null = null
  let capCents: number | null = null
  let carryHours: string | null = null
  let carryCents: number | null = null
  if (isDollar) {
    if (cap) {
      const cents = parseDecimalToCents(cap)
      if (cents === null || cents < 0) return null
      capCents = cents
    }
    if (carry) {
      const cents = parseDecimalToCents(carry)
      if (cents === null || cents < 0) return null
      carryCents = cents
    }
  } else {
    if (cap) {
      if (!Number.isFinite(Number(cap)) || Number(cap) < 0) return null
      capHours = cap
    }
    if (carry) {
      if (!Number.isFinite(Number(carry)) || Number(carry) < 0) return null
      carryHours = carry
    }
  }
  return {
    ...(id ? { id } : {}),
    name: values.name.trim(),
    code: values.code.trim(),
    category: values.category,
    unit: values.unit as TimeOffUnit,
    accrual_method: values.accrualMethod as TimeOffAccrualMethod,
    rate_hours: rateHours,
    rate_bp: rateBp,
    annual_cap_hours: capHours,
    annual_cap_cents: capCents,
    carryover_max_hours: carryHours,
    carryover_max_cents: carryCents,
    paid: values.paid,
    is_default: values.isDefault,
    is_active: values.isActive,
  }
}

export function timeOffPolicyFormValues(policy: TimeOffPolicy): TimeOffPolicyFormValues {
  let rate = policy.rate_hours
  if (policy.unit === 'dollars') {
    rate = (policy.rate_bp / 100).toString()
  } else if (policy.accrual_method === 'per_hour_worked') {
    rate = (policy.rate_bp / 10000).toString()
  }
  return {
    name: policy.name,
    code: policy.code,
    category: policy.category,
    unit: policy.unit as TimeOffPolicyFormValues['unit'],
    accrualMethod: policy.accrual_method,
    rate,
    annualCap:
      policy.unit === 'dollars'
        ? policy.annual_cap_cents === null
          ? ''
          : (policy.annual_cap_cents / 100).toString()
        : (policy.annual_cap_hours ?? ''),
    carryover:
      policy.unit === 'dollars'
        ? policy.carryover_max_cents === null
          ? ''
          : (policy.carryover_max_cents / 100).toString()
        : (policy.carryover_max_hours ?? ''),
    paid: policy.paid,
    isDefault: policy.is_default,
    isActive: policy.is_active,
  }
}

export function timeOffRequestPayload(request: TimeOffRequest): TimeOffRequestWritePayload {
  return {
    id: request.id,
    contact_id: request.contact_id,
    time_off_policy_id: request.time_off_policy_id,
    start_date: request.start_date,
    end_date: request.end_date,
    hours_per_day: request.hours_per_day,
    note: request.employee_note,
  }
}

export function timeOffRequestFormPayload(values: {
  id?: number
  contact_id: number
  time_off_policy_id: number
  start_date: string
  end_date: string
  hours_per_day: string
  note: string
}): TimeOffRequestWritePayload {
  return {
    ...(values.id ? { id: values.id } : {}),
    contact_id: values.contact_id,
    time_off_policy_id: values.time_off_policy_id,
    start_date: values.start_date,
    end_date: values.end_date,
    hours_per_day: values.hours_per_day,
    note: values.note,
  }
}

export interface PayrollSettingsFormValues {
  standardAnnualHours: string
  overtimeThreshold: string
  bankedLiability: boolean
  portalTeamCalendar: boolean
  contactName: string
  contactEmail: string
  contactPhone: string
  workLocation: string
}

export function payrollSettingsPayload(values: PayrollSettingsFormValues) {
  return {
    standard_annual_hours: Number(values.standardAnnualHours),
    overtime_weekly_threshold_hours: values.overtimeThreshold.trim(),
    banked_overtime_liability: values.bankedLiability,
    portal_team_calendar: values.portalTeamCalendar,
    payroll_contact_name: values.contactName.trim(),
    payroll_contact_email: values.contactEmail.trim(),
    payroll_contact_phone: values.contactPhone.trim(),
    payroll_work_location: values.workLocation.trim(),
  }
}
