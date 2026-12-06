import { listAll } from '@/listAll'
import { clientFor } from '@/auth/clients'

/**
 * Payroll and tax API: employee payroll profiles, pay runs, tax agencies and
 * codes, and sales-tax returns.
 *
 * Payroll requests mirror internal/web/payroll.go; tax requests mirror
 * internal/web/tax_portal.go. Amounts are exact integer cents on the wire and
 * in this module; display formatting never performs floating point accounting.
 */

const API_PREFIX = '/api/lineledger/companies'

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

export type PayFrequency = 'weekly' | 'biweekly' | 'semi_monthly' | 'monthly'

export type PayType = 'salary' | 'hourly' | 'commission'

export type PayRunStatus = 'draft' | 'posted' | 'voided' | (string & {})

export type TaxReturnStatus = 'prepared' | 'filed' | 'voided' | (string & {})

export const PAY_FREQUENCIES: PayFrequency[] = [
  'weekly',
  'biweekly',
  'semi_monthly',
  'monthly',
]

export interface EmployeePayrollProfileWritePayload {
  contact_id: number
  pay_frequency: PayFrequency
  pay_type: PayType
  /** The active amount: annual salary or hourly rate, matching pay_type. */
  rate_cents: number
  /** Annual salary, or null when another pay basis is selected. */
  annual_salary_cents?: number | null
  /** Hourly rate, or null when another pay basis is selected. */
  hourly_rate_cents?: number | null
  default_hours_per_period?: string
  vacation_rate_bps: number
  /** Write-only tax ID. An empty string clears the stored value. */
  tax_id?: string
  active: boolean
  accrue_vacation?: boolean
  date_of_birth?: string
  hire_date?: string
  termination_date?: string
  employee_id?: string
  job_title?: string
  class_id?: number
  location_id?: number
  payroll_schedule_id?: number
  wage_expense_account_id?: number
  banked_overtime_enabled?: boolean
  banked_overtime_agreement_date?: string
  banked_overtime_multiplier_bp?: number | null
  /** Company member who approves this employee's time-off requests first. */
  approver_user_id?: string
  /** Active explicit assignments; omitted keeps the stored set. */
  time_off_policies?: TimeOffPolicyAssignmentInput[]
}

export interface TimeOffPolicyAssignmentInput {
  time_off_policy_id: number
  opening_balance: string
  effective_date?: string
  rate_override?: string
}

export interface TimeOffPolicyAssignment {
  time_off_policy_id: number
  name: string
  accrual_method?: string
  unit: 'hours' | 'dollars' | (string & {})
  opening_balance: string
  effective_date?: string
  rate_override?: string
}

/** Employee profile projection with tax ID presence only. */
export interface EmployeePayrollProfileResult {
  id: number
  contact_id: number
  pay_frequency: PayFrequency | (string & {})
  pay_type: PayType | (string & {})
  rate_cents: number
  vacation_rate_bps: number
  has_tax_id: boolean
  active: boolean
  approver_user_id?: string
  time_off_policies?: TimeOffPolicyAssignment[]
}

/** Read projection of one employee profile. */
export interface PayrollAccrualBalance {
  code: string
  name: string
  balance_hours: string
  accrued_ytd_hours: string
  used_ytd_hours: string
  balance_cents: number
  accrued_ytd_cents: number
  used_ytd_cents: number
}

export interface EmployeePayrollProfileDetail extends EmployeePayrollProfileResult {
  annual_salary_cents: number
  hourly_rate_cents: number
  default_hours_per_period: string
  accrue_vacation: boolean
  date_of_birth?: string
  hire_date: string
  termination_date?: string
  opening_balances_as_of?: string
  opening_gross_cents?: number
  opening_tax_withheld_cents?: number
  opening_employee_deductions_cents?: number
  opening_net_pay_cents?: number
  opening_employer_contributions_cents?: number
  employee_id: string
  job_title: string
  class_id?: number
  location_id?: number
  payroll_schedule_id?: number
  wage_expense_account_id?: number
  banked_overtime_enabled: boolean
  banked_overtime_agreement_date: string
  banked_overtime_multiplier_bp?: number | null
  approver_user_id: string
  time_off_policies: TimeOffPolicyAssignment[]
  time_off_balances?: PayrollAccrualBalance[]
}

export interface PayrollProfileOption {
  user_id: string
  name: string
  email: string
}

export interface PayrollProfilePick {
  id: number
  name: string
  is_active?: boolean
}

export interface PayrollAccountOption {
  id: number
  code: string
  name: string
  is_active?: boolean
}

export interface PayrollProfileOptions {
  members: PayrollProfileOption[]
  time_off_policies: TimeOffPolicy[]
  classes: PayrollProfilePick[]
  locations: PayrollProfilePick[]
  payroll_schedules: PayrollProfilePick[]
  wage_expense_accounts: PayrollProfilePick[]
  expense_accounts: PayrollAccountOption[]
  liability_accounts: PayrollAccountOption[]
}

export interface TimeEntryHistoryItem {
  sequence: number
  action: string
  label: string
  actor: string
  recorded_at: string
  payload: {
    from?: string
    to?: string
    changes?: Record<string, { from?: unknown; to?: unknown }>
    attributes?: Record<string, unknown>
  }
}

export interface BilledTimeInvoice {
  id: number
  status: string
  contact_id: number
  total_cents: number
}


export interface PayrollProfileListResponse {
  items: EmployeePayrollProfileDetail[]
}

export type PayrollRecurringKind = 'earning' | 'deduction' | 'contribution' | 'accrual'

export interface PayrollRecurringItem {
  kind: PayrollRecurringKind
  code: string
  name: string
  type?: string
  calc_type?: 'fixed' | 'percent_of_gross' | (string & {})
  calc_basis?: string
  amount_cents: number
  percent_bp: number
  annual_maximum_cents?: number | null
  taxable?: boolean | null
  pre_tax?: boolean | null
  taxable_federal?: boolean | null
  taxable_provincial?: boolean | null
  pre_tax_federal?: boolean | null
  pre_tax_provincial?: boolean | null
  add_to_net_pay_only?: boolean | null
  add_to_bases_only: boolean
  subtract_from_salary: boolean
  expense_account_id?: number
  liability_account_id?: number
  active: boolean
}

export interface PayrollRecurringItemListResponse {
  items: PayrollRecurringItem[]
}

export interface PayRunLineInput {
  contact_id: number
  /** Decimal hours, e.g. "80" or "37.5". */
  hours?: string
  regular_pay_cents?: number
  manual_earnings?: Array<{
    code: string
    name?: string
    calc_kind?: string
    hours?: string
    multiplier_bp?: number
    amount_cents?: number
    expense_account_id?: number
  }>
}

export interface PayRunWritePayload {
  pay_run_no?: string
  payroll_schedule_id?: number | null
  bank_account_id?: number | null
  pay_frequency: PayFrequency
  period_start: string
  period_end: string
  pay_date: string
  items: PayRunLineInput[]
}

export interface PayRunManualEarning {
  code: string
  name?: string
  calc_kind?: 'hours' | 'amount' | (string & {})
  hours?: string
  multiplier_bp?: number
  amount_cents?: number
  expense_account_id?: number
  source?: string
}

export interface PayRunItemResult {
  tax_withheld_cents: number
  employee_deductions_cents: number
  employer_tax_cents: number
  employer_contributions_cents: number
  id: number
  contact_id: number
  pay_basis?: string
  default_hours_per_period?: string
  hours: string
  regular_pay_cents: number
  vacation_pay_cents: number
  gross_cents: number
  net_pay_cents: number
  manual_earnings?: PayRunManualEarning[]
}

export interface PayRunSummary {
  id: number
  pay_run_no: string
  pay_frequency: PayFrequency | (string & {})
  period_start: string
  period_end: string
  pay_date: string
  status: PayRunStatus
  gross_cents: number
  employee_deductions_cents: number
  net_cents: number
  employer_contributions_cents: number
  lines_count?: number
  updated: string
}

export interface PayRunResult extends PayRunSummary {
  payroll_schedule_id?: number
  bank_account_id?: number
  journal_entry_id?: number
  items: PayRunItemResult[]
}

export interface PayRunListResponse {
  items: PayRunSummary[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface PayRunPostingAccounts {
  wages_expense_account_id: number
  employer_tax_expense_account_id?: number
  income_tax_payable_account_id?: number
  net_pay_clearing_account_id: number
}

export interface TaxAgencyResult {
  id: number
  name: string
  registration_number: string
  liability_account_id: number
  is_active: boolean
}

export interface TaxAgencyListResponse {
  items: TaxAgencyResult[]
}

export interface TaxAgencyWritePayload {
  name: string
  registration_number: string
  liability_account_id: number
  is_active: boolean
}

export interface TaxCodeResult {
  id: number
  tax_agency_id: number
  code: string
  name: string
  /** Non-negative decimal string, e.g. "5.0000" or "13". */
  rate: string
  is_recoverable: boolean
  is_active: boolean
}

export interface TaxCodeListResponse {
  items: TaxCodeResult[]
}

export interface TaxCodeWritePayload {
  tax_agency_id: number
  code: string
  name: string
  /** Non-negative decimal string, e.g. "5.0000" or "13". */
  rate: string
  is_recoverable: boolean
  is_active: boolean
}

export interface TaxReturnSummary {
  id: number
  tax_return_no?: string
  tax_agency_id: number
  period_start: string
  period_end: string
  status: TaxReturnStatus
  sales_tax_cents: number
  input_tax_cents: number
  adjustments_cents: number
  net_tax_cents: number
  notes: string
  journal_entry_id?: number
  filed_at: string
}

export interface TaxReturnListResponse {
  items: TaxReturnSummary[]
  meta?: { page: number; per_page: number; total: number; total_pages: number }
}

export interface TaxReturnWritePayload {
  tax_agency_id: number
  tax_return_no?: string
  period_start: string
  period_end: string
  filing_reference?: string
  excluded_journal_line_ids?: number[]
  adjustments?: TaxFilingAdjustment[]
  adjustments_cents?: number
  notes?: string
}

export interface TaxReturnFilePayload {
  settlement_account_id: number
}

export interface TaxFilingLine {
  journal_line_id: number
  journal_entry_id: number
  entry_no: string
  entry_date: string
  source_type: string
  source_id?: number
  doc_label: string
  bucket: string
  amount_cents: number
  is_reversal: boolean
  excluded?: boolean
}

export interface TaxFilingAdjustment {
  id?: number
  kind: 'collected' | 'paid' | 'other' | (string & {})
  account_id: number
  amount_cents: number
  memo: string
}

export interface TaxFiling {
  id: number
  record_id?: string
  tax_return_no: string
  tax_agency_id: number
  period_start: string
  period_end: string
  status: 'draft' | 'filed' | 'void' | (string & {})
  collected_cents: number
  paid_cents: number
  other_adjustments_cents: number
  net_cents: number
  journal_entry_id?: number
  adjustment_journal_entry_id?: number | null
  reconciliation?: Record<string, number>
  filing_reference?: string | null
  notes?: string | null
  filed_at?: string | null
  voided_at?: string | null
  void_reason?: string | null
  lines?: TaxFilingLine[]
  ledger_only_lines?: TaxFilingLine[]
  adjustments?: TaxFilingAdjustment[]
}

export interface TaxPayment {
  id: number
  tax_return_id: number
  payment_no: string
  payment_date: string
  direction: 'outgoing' | 'incoming' | (string & {})
  status: string
  bank_account_id: number
  payment_method_id?: number
  reference?: string | null
  notes?: string | null
  net_amount_cents: number
  interest_cents: number
  interest_account_id?: number
  penalty_cents: number
  penalty_account_id?: number
  commission_cents: number
  commission_account_id?: number
  total_cents: number
  posted_at?: string | null
  voided_at?: string | null
  journal_entry_id?: number
}

export interface TaxReturnDetail {
  return: TaxFiling
  agency_name: string
  payments: TaxPayment[]
}

export interface TaxReturnOptions {
  agencies: { id: number; name: string; payable_account_id: number }[]
  accounts: { id: number; code: string; name: string; type: string; subtype: string }[]
  adjustment_accounts?: {
    id: number
    code: string
    name: string
    type: string
    subtype: string
    no_ledger_entry?: boolean
  }[]
  bank_accounts: { id: number; code: string; name: string; label: string }[]
  payment_methods: { id: number; name: string; is_cheque: boolean }[]
  next_return_no: string
  next_payment_no?: string
  /** The company's own date (not the browser's), from ledger.CompanyToday. */
  today?: string
}

export interface TaxFilingInput {
  tax_agency_id: number
  tax_return_no?: string
  period_start: string
  period_end: string
  filing_reference?: string
  notes?: string
  excluded_journal_line_ids?: number[]
  adjustments?: TaxFilingAdjustment[]
}

export interface TaxPaymentWritePayload {
  payment_no?: string
  payment_date: string
  direction: 'outgoing' | 'incoming'
  bank_account_id: number
  payment_method_id?: number
  reference?: string
  notes?: string
  net_amount_cents: number
  interest_cents?: number
  interest_account_id?: number
  penalty_cents?: number
  penalty_account_id?: number
  commission_cents?: number
  commission_account_id?: number
  post?: boolean
}

export interface PayrollChequeSummary {
  id: number
  pay_run_id?: number
  cheque_no: string
  cheque_date: string
  status: string
  payee_name: string
  amount_cents: number
}

export interface PayrollChequeListResponse {
  items: PayrollChequeSummary[]
}

export interface IssuePayrollChequesInput {
  starting_cheque_number: number
  bank_account_id: number
}

export interface PayrollSchedule {
  id: number
  record_id: string
  name: string
  frequency: PayFrequency | (string & {})
  periods_per_year: number
  anchor_period_end_date: string
  default_pay_offset_days: number
  is_active: boolean
}

export interface PayrollScheduleListResponse {
  items: PayrollSchedule[]
}

export interface PayrollScheduleWritePayload {
  id?: number
  name: string
  frequency: PayFrequency
  anchor_period_end_date: string
  default_pay_offset_days: number
  is_active: boolean
}

export interface PayRunEarningType {
  code: string
  label: string
}

export interface PayRunEarningTypeListResponse {
  items: PayRunEarningType[]
}

export interface NextPayPeriod {
  period_start: string
  period_end: string
  pay_date: string
}

export type TimeEntryStatus = 'pending' | 'approved' | 'rejected'

export interface TimeEntry {
  id: number
  contact_id: number
  date_worked: string
  hours: string
  pay_code: string
  pay_code_label: string
  description: string
  billable: boolean
  customer_id: number | null
  item_id: number | null
  billable_rate_cents: number | null
  class_id: number | null
  location_id: number | null
  status: TimeEntryStatus | (string & {})
  pay_run_id: number | null
  invoice_id: number | null
  time_off_request_id: number | null
}

export interface TimeEntryListResponse {
  items: TimeEntry[]
}

export interface TimeEntryWritePayload {
  id?: number
  contact_id: number
  date_worked: string
  hours: string
  pay_code: string
  description: string
  billable: boolean
  customer_id?: number | null
  item_id?: number | null
  billable_rate_cents?: number | null
  class_id?: number | null
  location_id?: number | null
}

export interface TimeEntryFilters {
  status?: string
  employee?: number
  customer?: number
  pay_code?: string
}

export interface TimeEntryPayCodeListResponse {
  options: Record<string, string>
}

export interface PayrollOption {
  id: number
  name: string
  default_price_cents?: number
}

export interface TimeEntryOptions {
  employees: PayrollOption[]
  customers: PayrollOption[]
  items: PayrollOption[]
  classes: PayrollOption[]
  locations: PayrollOption[]
}

export interface PullTimeEntriesResult {
  employees: number
  entries: number
  hours: number
  hourly_employees: number
  outside_period: number
  salaried_regular: number
  by_code: Record<string, number>
}

export type TimeOffPolicyCategory = 'vacation' | 'sick' | 'personal' | 'bereavement' | 'other' | 'unpaid'
export type TimeOffUnit = 'hours' | 'dollars'
export type TimeOffAccrualMethod = 'manual' | 'beginning_of_year' | 'anniversary' | 'per_pay_period' | 'per_hour_worked'

export interface TimeOffPolicy {
  id: number
  record_id: string
  name: string
  code: string
  category: TimeOffPolicyCategory | (string & {})
  unit: TimeOffUnit | (string & {})
  accrual_method: TimeOffAccrualMethod | (string & {})
  rate_hours: string
  rate_bp: number
  annual_cap_hours: string | null
  annual_cap_cents: number | null
  carryover_max_hours: string | null
  carryover_max_cents: number | null
  paid: boolean
  is_default: boolean
  is_active: boolean
}

export interface TimeOffPolicyListResponse {
  items: TimeOffPolicy[]
}

export interface TimeOffPolicyWritePayload {
  id?: number
  name: string
  code: string
  category: string
  unit: TimeOffUnit
  accrual_method: TimeOffAccrualMethod
  rate_hours: string
  rate_bp: number
  annual_cap_hours: string | null
  annual_cap_cents: number | null
  carryover_max_hours: string | null
  carryover_max_cents: number | null
  paid: boolean
  is_default: boolean
  is_active: boolean
}

export type TimeOffRequestStatus = 'pending' | 'manager_approved' | 'approved' | 'denied' | 'cancelled'

export interface TimeOffRequest {
  id: number
  contact_id: number
  employee_name: string
  time_off_policy_id: number
  policy_name: string
  start_date: string
  end_date: string
  hours_per_day: string
  total_hours: string
  employee_note: string
  status: TimeOffRequestStatus | (string & {})
  manager_decided_by_name: string
  manager_decided_at: string
  manager_note: string
  decided_by_name: string
  decided_at: string
  decision_note: string
}

export interface TimeOffRequestListResponse {
  items: TimeOffRequest[]
}

export interface TimeOffRequestWritePayload {
  id?: number
  contact_id: number
  time_off_policy_id: number
  start_date: string
  end_date: string
  hours_per_day: string
  note: string
}

export interface TimeOffRequestFilters {
  status?: string
  employee?: number
  policy?: number
  from?: string
  to?: string
}

export type TimeOffDecision = 'manager-approve' | 'approve' | 'deny' | 'cancel'

export interface TimeOffBalanceProjection {
  current: number
  pending: number
  projected: number
}

export interface EditLockCredentials {
  token: string
  version: string
}

export interface PayrollOverview {
  employees: number
  enrolled: number
  active_schedules: number
}

export interface PayrollApi {
  getPayrollOverview(slug: string): Promise<PayrollOverview>
  saveEmployeePayrollProfile(
    slug: string,
    payload: EmployeePayrollProfileWritePayload,
  ): Promise<EmployeePayrollProfileResult>
  listEmployeeProfiles(slug: string): Promise<PayrollProfileListResponse>
  getEmployeeProfile(slug: string, contactId: number): Promise<EmployeePayrollProfileDetail>
  listPayrollRecurringItems(
    slug: string,
    contactId: number,
  ): Promise<PayrollRecurringItemListResponse>
  savePayrollRecurringItems(
    slug: string,
    contactId: number,
    items: PayrollRecurringItem[],
  ): Promise<void>
  listPayRuns(slug: string, filter?: { status?: string; page?: number; per_page?: number }): Promise<PayRunListResponse>
  payRunEarningTypes(slug: string): Promise<PayRunEarningTypeListResponse>
  getPayRun(slug: string, id: number): Promise<PayRunResult>
  createPayRun(slug: string, payload: PayRunWritePayload): Promise<PayRunResult>
  recalculatePayRun(slug: string, id: number, payload: PayRunWritePayload): Promise<PayRunResult>
  postPayRun(slug: string, id: number, accounts: PayRunPostingAccounts): Promise<PayRunResult>
  issuePayrollCheques(
    slug: string,
    id: number,
    input: IssuePayrollChequesInput,
  ): Promise<PayrollChequeListResponse>
  voidPayRun(slug: string, id: number): Promise<PayRunResult>
  listPayrollCheques(slug: string): Promise<PayrollChequeListResponse>
  voidPayrollCheque(slug: string, id: number): Promise<void>
  listPaySchedules(slug: string): Promise<PayrollScheduleListResponse>
  savePaySchedule(
    slug: string,
    payload: PayrollScheduleWritePayload,
    lock?: EditLockCredentials,
  ): Promise<PayrollSchedule>
  nextPayPeriod(slug: string, id: number): Promise<NextPayPeriod>
  listTimeEntries(slug: string, filters?: TimeEntryFilters): Promise<TimeEntryListResponse>
  saveTimeEntry(slug: string, payload: TimeEntryWritePayload): Promise<TimeEntry>
  billTimeEntries(slug: string, customerId: number): Promise<BilledTimeInvoice>
  timeEntryHistory(slug: string, id: number): Promise<{ items: TimeEntryHistoryItem[] }>
  payrollProfileOptions(slug: string): Promise<PayrollProfileOptions>
  setTimeEntryStatus(
    slug: string,
    ids: number[],
    status: TimeEntryStatus,
  ): Promise<{ changed: number }>
  timeEntryPayCodes(slug: string): Promise<TimeEntryPayCodeListResponse>
  timeEntryOptions(slug: string): Promise<TimeEntryOptions>
  pullTimeEntries(slug: string, runId: number): Promise<PullTimeEntriesResult>
  listTimeOffPolicies(slug: string): Promise<TimeOffPolicyListResponse>
  saveTimeOffPolicy(
    slug: string,
    payload: TimeOffPolicyWritePayload,
    lock?: EditLockCredentials,
  ): Promise<TimeOffPolicy>
  listTimeOffRequests(
    slug: string,
    filters?: TimeOffRequestFilters,
  ): Promise<TimeOffRequestListResponse>
  saveTimeOffRequest(
    slug: string,
    payload: TimeOffRequestWritePayload,
  ): Promise<TimeOffRequest>
  decideTimeOffRequest(
    slug: string,
    id: number,
    decision: TimeOffDecision,
    note: string,
    generateEntries?: boolean,
  ): Promise<TimeOffRequest>
  timeOffBalanceProjection(
    slug: string,
    contactId: number,
    policyId: number,
    excludeId?: number,
  ): Promise<TimeOffBalanceProjection>
  sendEmployeePortalInvite(
    slug: string,
    contactId: number,
  ): Promise<EmployeePortalInviteResult>
  payStubPDF(slug: string, payRunItemId: number): Promise<Blob>
  listTaxAgencies(slug: string): Promise<TaxAgencyListResponse>
  createTaxAgency(slug: string, payload: TaxAgencyWritePayload): Promise<TaxAgencyResult>
  listTaxCodes(slug: string): Promise<TaxCodeListResponse>
  createTaxCode(slug: string, payload: TaxCodeWritePayload): Promise<TaxCodeResult>
  listTaxReturns(slug: string, filter?: { q?: string; status?: string; page?: number; per_page?: number }): Promise<TaxReturnListResponse>
  getTaxReturn(slug: string, id: number): Promise<TaxReturnDetail>
  taxReturnOptions(slug: string, taxAgencyId?: number): Promise<TaxReturnOptions>
  previewTaxReturn(slug: string, payload: TaxFilingInput): Promise<TaxFiling>
  createTaxReturn(slug: string, payload: TaxReturnWritePayload): Promise<TaxFiling>
  saveTaxReturn(slug: string, id: number, payload: TaxFilingInput, lease?: EditLockCredentials): Promise<TaxFiling>
  fileTaxReturn(
    slug: string,
    id: number,
    payload: TaxReturnFilePayload,
  ): Promise<TaxReturnSummary>
  postTaxReturn(
    slug: string,
    id: number,
    acceptedDifferenceCents: number | null,
    lease?: EditLockCredentials,
  ): Promise<TaxFiling>
  voidTaxReturn(slug: string, id: number): Promise<TaxReturnSummary>
  cancelTaxReturn(slug: string, id: number, reason: string, lease?: EditLockCredentials): Promise<TaxFiling>
  createTaxPayment(slug: string, returnId: number, payload: TaxPaymentWritePayload): Promise<TaxPayment>
  updateTaxPayment(
    slug: string,
    returnId: number,
    paymentId: number,
    payload: TaxPaymentWritePayload,
    lease?: EditLockCredentials,
  ): Promise<TaxPayment>
  getTaxPayment(slug: string, returnId: number, paymentId: number): Promise<TaxPayment>
  postTaxPayment(slug: string, returnId: number, paymentId: number, lease?: EditLockCredentials): Promise<TaxPayment>
  deleteTaxPayment(slug: string, returnId: number, paymentId: number, lease?: EditLockCredentials): Promise<void>
}

export interface EmployeePortalInviteResult {
  status: string
  sent: boolean
  email: string
}

export interface PayrollApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable staff token source. Defaults to the staff PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class PayrollApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'PayrollApiError'
    this.status = status
    this.payload = payload
  }
}

export function createPayrollApi(options: PayrollApiOptions = {}): PayrollApi {
  const baseURL = options.baseUrl ?? ''

  function staffToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor('staff').authStore.token || null
  }

  async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers)
    headers.set('Accept', 'application/json')
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }

    let body = init.body
    if (body !== undefined && body !== null && !(body instanceof FormData)) {
      headers.set('Content-Type', 'application/json')
      body = JSON.stringify(body)
    }

    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { ...init, headers, body })
    } catch {
      throw new PayrollApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new PayrollApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  function json<T>(
    path: string,
    method: string,
    body?: unknown,
    lock?: EditLockCredentials,
  ): Promise<T> {
    const headers = new Headers()
    if (lock?.token) {
      headers.set('X-Edit-Lock-Token', lock.token)
    }
    if (lock?.version) {
      headers.set('X-Edit-Lock-Version', lock.version)
    }
    return request<T>(path, {
      method,
      ...(headers.keys().next().done ? {} : { headers }),
      ...(body === undefined ? {} : { body: body as BodyInit }),
    })
  }

  function documentPath(slug: string, segment: string, id?: number): string {
    const base = `${companyBase(slug)}/${segment}`
    return id === undefined ? base : `${base}/${encodeURIComponent(String(id))}`
  }

  async function blob(path: string): Promise<Blob> {
    const headers = new Headers({ Accept: 'application/pdf' })
    const token = staffToken()
    if (token) {
      headers.set('Authorization', `Bearer ${token}`)
    }
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { method: 'GET', headers })
    } catch {
      throw new PayrollApiError(0, 'network')
    }
    if (!response.ok) {
      const payload = await readPayload(response)
      throw new PayrollApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return response.blob()
  }

  return {
    getPayrollOverview(slug) {
      return request<PayrollOverview>(`${companyBase(slug)}/payroll/overview`)
    },

    saveEmployeePayrollProfile(slug, payload) {
      return json<EmployeePayrollProfileResult>(
        `${companyBase(slug)}/payroll/profiles`,
        'POST',
        payload,
      )
    },

    listEmployeeProfiles(slug) {
      return request<PayrollProfileListResponse>(`${companyBase(slug)}/payroll/profiles`)
    },

    getEmployeeProfile(slug, contactId) {
      return request<EmployeePayrollProfileDetail>(
        `${companyBase(slug)}/payroll/profiles/${encodeURIComponent(String(contactId))}`,
      )
    },

    listPayrollRecurringItems(slug, contactId) {
      return request<PayrollRecurringItemListResponse>(
        `${companyBase(slug)}/payroll/profiles/${encodeURIComponent(String(contactId))}/recurring-items`,
      )
    },

    async savePayrollRecurringItems(slug, contactId, items) {
      await json<unknown>(
        `${companyBase(slug)}/payroll/profiles/${encodeURIComponent(String(contactId))}/recurring-items`,
        'PUT',
        { items },
      )
    },

    payRunEarningTypes(slug) {
      return request<PayRunEarningTypeListResponse>(
        `${companyBase(slug)}/payroll/pay-run-earning-types`,
      )
    },

    listPayRuns(slug, filter = {}) {
      const query = new URLSearchParams()
      if (filter.status) query.set('status', filter.status)
      if (filter.page) query.set('page', String(filter.page))
      if (filter.per_page) query.set('per_page', String(filter.per_page))
      const suffix = query.toString()
      return request<PayRunListResponse>(documentPath(slug, 'payroll/pay-runs') + (suffix ? `?${suffix}` : ''))
    },

    getPayRun(slug, id) {
      return request<PayRunResult>(documentPath(slug, 'payroll/pay-runs', id))
    },

    createPayRun(slug, payload) {
      return json<PayRunResult>(documentPath(slug, 'payroll/pay-runs'), 'POST', payload)
    },

    recalculatePayRun(slug, id, payload) {
      return json<PayRunResult>(
        `${documentPath(slug, 'payroll/pay-runs', id)}/actions/recalculate`,
        'POST',
        payload,
      )
    },

    postPayRun(slug, id, accounts) {
      return json<PayRunResult>(
        `${documentPath(slug, 'payroll/pay-runs', id)}/actions/post`,
        'POST',
        accounts,
      )
    },

    voidPayRun(slug, id) {
      return json<PayRunResult>(
        `${documentPath(slug, 'payroll/pay-runs', id)}/actions/void`,
        'POST',
      )
    },

    issuePayrollCheques(slug, id, input) {
      return json<PayrollChequeListResponse>(
        `${documentPath(slug, 'payroll/pay-runs', id)}/actions/issue-cheques`,
        'POST',
        input,
      )
    },

    listPayrollCheques(slug) {
      return request<PayrollChequeListResponse>(`${companyBase(slug)}/payroll/cheques`)
    },

    async voidPayrollCheque(slug, id) {
      await json<unknown>(
        `${companyBase(slug)}/payroll/cheques/${encodeURIComponent(String(id))}/actions/void`,
        'POST',
      )
    },

    listPaySchedules(slug) {
      return request<PayrollScheduleListResponse>(`${companyBase(slug)}/payroll/schedules`)
    },

    savePaySchedule(slug, payload, lock) {
      return json<PayrollSchedule>(`${companyBase(slug)}/payroll/schedules`, 'POST', payload, lock)
    },

    nextPayPeriod(slug, id) {
      return request<NextPayPeriod>(
        `${companyBase(slug)}/payroll/schedules/${encodeURIComponent(String(id))}/next-period`,
      )
    },

    listTimeEntries(slug, filters = {}) {
      const query = new URLSearchParams()
      for (const [key, value] of Object.entries(filters)) {
        if (value !== undefined && value !== '' && value !== null) {
          query.set(key, String(value))
        }
      }
      const suffix = query.toString() ? `?${query.toString()}` : ''
      return request<TimeEntryListResponse>(`${companyBase(slug)}/payroll/time-entries${suffix}`)
    },

    saveTimeEntry(slug, payload) {
      return json<TimeEntry>(`${companyBase(slug)}/payroll/time-entries`, 'POST', payload)
    },

    billTimeEntries(slug, customerId) {
      return json<BilledTimeInvoice>(`${companyBase(slug)}/payroll/time-entries/bill`, 'POST', {
        customer_id: customerId,
      })
    },

    timeEntryHistory(slug, id) {
      return request<{ items: TimeEntryHistoryItem[] }>(
        `${companyBase(slug)}/payroll/time-entries/${encodeURIComponent(String(id))}/history`,
      )
    },

    payrollProfileOptions(slug) {
      return request<PayrollProfileOptions>(`${companyBase(slug)}/payroll/profile-options`)
    },

    setTimeEntryStatus(slug, ids, status) {
      return json<{ changed: number }>(
        `${companyBase(slug)}/payroll/time-entries/status`,
        'POST',
        { ids, status },
      )
    },

    timeEntryPayCodes(slug) {
      return request<TimeEntryPayCodeListResponse>(
        `${companyBase(slug)}/payroll/time-entry-pay-codes`,
      )
    },

    timeEntryOptions(slug) {
      return request<TimeEntryOptions>(`${companyBase(slug)}/payroll/time-entry-options`)
    },

    pullTimeEntries(slug, runId) {
      return json<PullTimeEntriesResult>(
        `${companyBase(slug)}/payroll/pay-runs/${encodeURIComponent(String(runId))}/actions/pull-time-entries`,
        'POST',
      )
    },

    listTimeOffPolicies(slug) {
      return request<TimeOffPolicyListResponse>(
        `${companyBase(slug)}/payroll/time-off-policies`,
      )
    },

    saveTimeOffPolicy(slug, payload, lock) {
      return json<TimeOffPolicy>(
        `${companyBase(slug)}/payroll/time-off-policies`,
        'POST',
        payload,
        lock,
      )
    },

    listTimeOffRequests(slug, filters = {}) {
      const query = new URLSearchParams()
      for (const [key, value] of Object.entries(filters)) {
        if (value !== undefined && value !== '' && value !== null) {
          query.set(key, String(value))
        }
      }
      const suffix = query.toString() ? `?${query.toString()}` : ''
      return request<TimeOffRequestListResponse>(
        `${companyBase(slug)}/payroll/time-off-requests${suffix}`,
      )
    },

    saveTimeOffRequest(slug, payload) {
      return json<TimeOffRequest>(
        `${companyBase(slug)}/payroll/time-off-requests`,
        'POST',
        payload,
      )
    },

    decideTimeOffRequest(slug, id, decision, note, generateEntries) {
      return json<TimeOffRequest>(
        `${companyBase(slug)}/payroll/time-off-requests/${encodeURIComponent(String(id))}/actions/${decision}`,
        'POST',
        {
          note,
          ...(generateEntries === undefined ? {} : { generate_entries: generateEntries }),
        },
      )
    },

    timeOffBalanceProjection(slug, contactId, policyId, excludeId) {
      const query = new URLSearchParams({
        contact: String(contactId),
        policy: String(policyId),
      })
      if (excludeId !== undefined) {
        query.set('exclude', String(excludeId))
      }
      return request<TimeOffBalanceProjection>(
        `${companyBase(slug)}/payroll/time-off-requests/projection?${query.toString()}`,
      )
    },

    sendEmployeePortalInvite(slug, contactId) {
      return json<EmployeePortalInviteResult>(
        `${companyBase(slug)}/payroll/employees/${encodeURIComponent(String(contactId))}/portal-invite`,
        'POST',
        {},
      )
    },

    payStubPDF(slug, payRunItemId) {
      return blob(
        `${companyBase(slug)}/pay-runs/lines/${encodeURIComponent(String(payRunItemId))}/stub`,
      )
    },

    listTaxAgencies(slug) {
      return request<TaxAgencyListResponse>(documentPath(slug, 'tax-agencies'))
    },

    createTaxAgency(slug, payload) {
      return json<TaxAgencyResult>(documentPath(slug, 'tax-agencies'), 'POST', payload)
    },

    listTaxCodes(slug) {
      return request<TaxCodeListResponse>(documentPath(slug, 'tax-codes'))
    },

    createTaxCode(slug, payload) {
      return json<TaxCodeResult>(documentPath(slug, 'tax-codes'), 'POST', payload)
    },

    listTaxReturns(slug, filter = {}) {
      const query = new URLSearchParams()
      if (filter.q) query.set('q', filter.q)
      if (filter.status && filter.status !== 'all') query.set('status', filter.status)
      if (filter.page) query.set('page', String(filter.page))
      if (filter.per_page) query.set('per_page', String(filter.per_page))
      const path = documentPath(slug, 'tax-returns')
      if (filter.page) {
        return request<TaxReturnListResponse>(query.size ? `${path}?${query}` : path)
      }
      return listAll<TaxReturnListResponse>(request, query.size ? `${path}?${query}` : path)
    },

    getTaxReturn(slug, id) {
      return request<TaxReturnDetail>(documentPath(slug, 'tax-returns', id))
    },

    taxReturnOptions(slug, taxAgencyId) {
      const query = taxAgencyId ? `?tax_agency_id=${encodeURIComponent(String(taxAgencyId))}` : ''
      return request<TaxReturnOptions>(`${documentPath(slug, 'tax-returns')}/options${query}`)
    },

    previewTaxReturn(slug, payload) {
      return json<TaxFiling>(`${documentPath(slug, 'tax-returns')}/preview`, 'POST', payload)
    },

    saveTaxReturn(slug, id, payload, lock) {
      return json<TaxFiling>(documentPath(slug, 'tax-returns', id), 'PUT', payload, lock)
    },

    postTaxReturn(slug, id, acceptedDifferenceCents, lock) {
      return json<TaxFiling>(
        `${documentPath(slug, 'tax-returns', id)}/actions/post`,
        'POST',
        { accepted_difference_cents: acceptedDifferenceCents },
        lock,
      )
    },

    cancelTaxReturn(slug, id, reason, lock) {
      return json<TaxFiling>(
        `${documentPath(slug, 'tax-returns', id)}/actions/void`,
        'POST',
        { reason },
        lock,
      )
    },

    createTaxPayment(slug, returnId, payload) {
      return json<TaxPayment>(
        `${documentPath(slug, 'tax-returns', returnId)}/payments`,
        'POST',
        payload,
      )
    },

    updateTaxPayment(slug, returnId, paymentId, payload, lock) {
      return json<TaxPayment>(
        `${documentPath(slug, 'tax-returns', returnId)}/payments/${encodeURIComponent(String(paymentId))}`,
        'PUT',
        payload,
        lock,
      )
    },

    getTaxPayment(slug, returnId, paymentId) {
      return request<TaxPayment>(
        `${documentPath(slug, 'tax-returns', returnId)}/payments/${encodeURIComponent(String(paymentId))}`,
      )
    },

    postTaxPayment(slug, returnId, paymentId, lock) {
      return json<TaxPayment>(
        `${documentPath(slug, 'tax-returns', returnId)}/payments/${encodeURIComponent(String(paymentId))}/actions/post`,
        'POST',
        undefined,
        lock,
      )
    },

    deleteTaxPayment(slug, returnId, paymentId, lock) {
      return request<void>(
        `${documentPath(slug, 'tax-returns', returnId)}/payments/${encodeURIComponent(String(paymentId))}`,
        { method: 'DELETE', ...(lock ? { headers: { 'X-Edit-Lock-Token': lock.token, 'X-Edit-Lock-Version': lock.version } } : {}) },
      )
    },

    createTaxReturn(slug, payload) {
      return json<TaxFiling>(`${documentPath(slug, 'tax-returns')}/drafts`, 'POST', payload)
    },

    fileTaxReturn(slug, id, payload) {
      return json<TaxReturnSummary>(
        `${documentPath(slug, 'tax-returns', id)}/actions/file`,
        'POST',
        payload,
      )
    },

    voidTaxReturn(slug, id) {
      return json<TaxReturnSummary>(
        `${documentPath(slug, 'tax-returns', id)}/actions/void`,
        'POST',
      )
    },

  }
}

async function readPayload(response: Response): Promise<unknown> {
  const text = await response.text()
  if (!text) {
    return null
  }
  try {
    return JSON.parse(text) as unknown
  } catch {
    return text
  }
}

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'message' in payload) {
    const message = (payload as { message?: unknown }).message
    if (typeof message === 'string' && message.trim()) {
      return message
    }
  }
  if (typeof payload === 'string' && payload.trim()) {
    return payload
  }
  return `Payroll request failed (${status}).`
}

/** Default client bound to the same-origin staff session. */
export const payrollApi: PayrollApi = createPayrollApi()
