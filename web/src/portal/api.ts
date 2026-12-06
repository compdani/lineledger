import { clientFor } from '@/auth/clients'
import type { PortalAudience } from '@/auth/constants'

/**
 * Portal self-service API: a customer's invoices, statement and PDFs, and an
 * employee's pay stubs.
 *
 * Requests mirror internal/web/portal.go and internal/web/tax_portal.go. Amounts
 * are exact integer cents on the wire; views format them with formatCents.
 */

const API_PREFIX = '/api/lineledger/portal'

export interface PortalCompany {
  name: string
  slug: string
  currency_code: string
}

export interface PortalCustomer {
  id: number
  name: string
  email: string
}

export interface PortalInvoice {
  id: number
  invoice_no: string
  invoice_date: string
  due_date: string
  status: string
  subtotal_cents: number
  tax_cents: number
  total_cents: number
  amount_paid_cents: number
  reconciled_cents: number
  balance_cents: number
  currency_code: string
  open: boolean
}

export interface PortalInvoiceLine {
  description: string
  quantity: string
  unit_price_cents: number
  line_subtotal_cents: number
  line_tax_cents: number
  line_total_cents: number
}

export interface PortalInvoicePaymentRequest {
  id: number
  label: string
  request_type: 'percent' | 'fixed'
  percent?: string
  amount_cents: number
  due_date?: string
  status: 'requested' | 'paid' | 'cancelled'
  sort_order: number
}

export interface PortalInvoiceDetail extends PortalInvoice {
  customer_po: string
  lines: PortalInvoiceLine[]
  payment_schedule?: PortalInvoicePaymentRequest[]
  show_payment_schedule?: boolean
  payment_instructions: string
  payments_enabled: boolean
}

export interface PortalInvoiceListResponse {
  customer: PortalCustomer
  company: PortalCompany
  items: PortalInvoice[]
  total_due_cents: number
  payable_cents?: number
  payment_instructions?: string
  payments_enabled: boolean
}

export interface PortalStatementLine {
  date: string
  type: string
  doc_no: string
  memo: string
  debit_cents: number
  credit_cents: number
  running_cents: number
}

export interface PortalStatement {
  customer: PortalCustomer
  company: PortalCompany
  start: string
  end: string
  opening_cents: number
  period_debit_cents: number
  period_credit_cents: number
  closing_cents: number
  lines: PortalStatementLine[]
}

export interface PortalPayStub {
  id: number
  pay_run_id: number
  pay_run_no: string
  period_start: string
  period_end: string
  pay_date: string
  /** Decimal hours, e.g. "80" or "37.5". */
  hours: string
  regular_pay_cents: number
  vacation_pay_cents: number
  gross_cents: number
  tax_withheld_cents: number
  employee_deductions_cents: number
  net_pay_cents: number
}

export interface PortalPayStubListResponse {
  items: PortalPayStub[]
}

export interface EmployeePayStub extends PortalPayStub {
  pay_frequency: string
  status: string
  employee_name: string
  employee_no: string
  job_title: string
  hourly_rate_cents: number
  vacation_accrued_cents: number
  employer_contributions_cents: number
  ytd_prior_gross_cents: number
  ytd_prior_deductions_cents: number
  ytd_prior_net_cents: number
  ytd_gross_cents: number
  ytd_deductions_cents: number
  ytd_net_cents: number
}

export interface EmployeeBalance {
  code: string
  name: string
  unit: 'hours' | 'dollars' | (string & {})
  balance: number
  balance_cents: number
  balance_hours: number
}

export interface EmployeePortalCompany {
  name: string
  slug: string
  currency_code: string
}

export interface EmployeePortalDashboard {
  company: EmployeePortalCompany
  employee_name: string
  employee_no: string
  job_title: string
  email: string
  today: string
  pay_stubs: EmployeePayStub[]
  ytd?: EmployeePayStub
  balances: EmployeeBalance[]
  team_calendar: boolean
}

export interface EmployeeInfo {
  name: string
  email: string
  employee_no: string
  job_title: string
  billing_line1: string
  billing_line2: string
  billing_city: string
  billing_region: string
  billing_postal_code: string
  billing_country: string
  has_password: boolean
  version: string
}

export interface EmployeePasswordSignInResponse {
  token: string
}

export interface EmployeePasswordPayload {
  current_password: string
  password: string
  password_confirmation: string
}

export interface EmployeePasswordChangeResponse {
  token: string
  has_password: boolean
}

export interface EmployeeInfoPayload {
  billing_line1: string
  billing_line2: string
  billing_city: string
  billing_region: string
  billing_postal_code: string
  billing_country: string
  version: string
}

export interface EmployeeTimeEntry {
  id: number
  contact_id: number
  date_worked: string
  hours: string
  pay_code: string
  pay_code_label: string
  description: string
  billable: boolean
  customer_id?: number | null
  item_id?: number | null
  billable_rate_cents?: number | null
  class_id?: number | null
  location_id?: number | null
  status: 'pending' | 'approved' | 'rejected' | (string & {})
  pay_run_id?: number | null
  invoice_id?: number | null
  time_off_request_id?: number | null
}

export interface EmployeePayCode {
  code: string
  label: string
}

export interface EmployeeOption {
  id: number
  name: string
  default_price_cents?: number
}

export interface EmployeeTimePage {
  entries: EmployeeTimeEntry[]
  pay_codes: Record<string, string>
  pay_code_list: EmployeePayCode[]
  customers: EmployeeOption[]
  items: EmployeeOption[]
  classes: EmployeeOption[]
  today: string
  lock_date: string
  max_hours: number
}

export interface EmployeeTimeEntryPayload {
  date_worked: string
  hours: string
  pay_code: string
  description: string
  billable: boolean
  customer_id?: number | null
  item_id?: number | null
  class_id?: number | null
}

export interface EmployeeTimeHistoryItem {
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

export interface EmployeeTimeOffPolicy {
  id: number
  name: string
  code: string
  unit: 'hours' | 'dollars' | (string & {})
  is_default: boolean
  balance: number
  balance_cents: number
  balance_hours: number
}

export interface EmployeeProjection {
  current: number
  pending: number
  projected: number
}

export interface EmployeeTimeOffRequest {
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
  status: string
  manager_decided_by_name: string
  manager_decided_at: string
  manager_note: string
  decided_by_name: string
  decided_at: string
  decision_note: string
}

export interface EmployeeTeamAbsence {
  id: number
  employee_name: string
  policy_name: string
  start_date: string
  end_date: string
}

export interface EmployeeTimeOffPage {
  suggested_hours_per_day?: string
  policies: EmployeeTimeOffPolicy[]
  requests: EmployeeTimeOffRequest[]
  projections: Record<string, EmployeeProjection>
  team_calendar: boolean
  team_absences: EmployeeTeamAbsence[]
  today: string
  month: string
}

export interface EmployeeTimeOffPayload {
  time_off_policy_id: number
  start_date: string
  end_date: string
  hours_per_day: string
  note: string
}

export interface PortalApi {
  listCustomerInvoices(slug: string): Promise<PortalInvoiceListResponse>
  getCustomerInvoice(slug: string, id: number | string): Promise<PortalInvoiceDetail>
  getCustomerStatement(slug: string, start?: string, end?: string): Promise<PortalStatement>
  customerInvoicePDF(slug: string, id: number | string): Promise<Blob>
  customerStatementPDF(slug: string, start: string, end: string): Promise<Blob>
  listEmployeePayStubs(slug: string): Promise<PortalPayStubListResponse>
  employeeDashboard(slug: string): Promise<EmployeePortalDashboard>
  employeeInfo(slug: string): Promise<EmployeeInfo>
  updateEmployeeInfo(slug: string, payload: EmployeeInfoPayload): Promise<EmployeeInfo>
  employeePasswordSignIn(slug: string, email: string, password: string): Promise<EmployeePasswordSignInResponse>
  setEmployeePassword(slug: string, payload: EmployeePasswordPayload): Promise<EmployeePasswordChangeResponse>
  employeeTime(slug: string): Promise<EmployeeTimePage>
  createEmployeeTime(slug: string, payload: EmployeeTimeEntryPayload): Promise<EmployeeTimeEntry>
  updateEmployeeTime(slug: string, id: number | string, payload: EmployeeTimeEntryPayload): Promise<EmployeeTimeEntry>
  deleteEmployeeTime(slug: string, id: number | string): Promise<void>
  employeeTimeHistory(slug: string, id: number | string): Promise<{ items: EmployeeTimeHistoryItem[] }>
  employeeTimeOff(slug: string, from?: string, to?: string): Promise<EmployeeTimeOffPage>
  submitEmployeeTimeOff(slug: string, payload: EmployeeTimeOffPayload): Promise<EmployeeTimeOffRequest>
  cancelEmployeeTimeOff(slug: string, id: number | string): Promise<EmployeeTimeOffRequest>
  employeePayStubPDF(slug: string, id: number | string): Promise<Blob>
  logoutEmployee(slug: string): Promise<void>
}

export interface PortalApiOptions {
  /** Injectable fetch for unit tests. Defaults to the global fetch. */
  fetchImpl?: typeof fetch
  /** Injectable portal token source. Defaults to the audience's PocketBase store. */
  token?: () => string | null
  /** Same-origin by default; tests may pass an absolute origin. */
  baseUrl?: string
}

export class PortalApiError extends Error {
  readonly status: number
  readonly payload: unknown

  constructor(status: number, message: string, payload: unknown = null) {
    super(message)
    this.name = 'PortalApiError'
    this.status = status
    this.payload = payload
  }
}

export function createPortalApi(
  audience: PortalAudience,
  options: PortalApiOptions = {},
): PortalApi {
  const baseURL = options.baseUrl ?? ''

  function portalToken(): string | null {
    if (options.token) {
      return options.token()
    }
    return clientFor(audience).authStore.token || null
  }

  function headers(accept: string): Headers {
    const values = new Headers()
    values.set('Accept', accept)
    const token = portalToken()
    if (token) {
      values.set('Authorization', `Bearer ${token}`)
    }
    return values
  }

  function portalPath(kind: PortalAudience, slug: string, segment: string): string {
    const base = `${API_PREFIX}/${kind}/${encodeURIComponent(slug)}`
    return segment ? `${base}/${segment}` : base
  }

  async function request<T>(path: string): Promise<T> {
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { method: 'GET', headers: headers('application/json') })
    } catch {
      throw new PortalApiError(0, 'network')
    }

    const payload = await readPayload(response)
    if (!response.ok) {
      throw new PortalApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  async function requestBlob(path: string): Promise<Blob> {
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, { method: 'GET', headers: headers('application/pdf') })
    } catch {
      throw new PortalApiError(0, 'network')
    }
    if (!response.ok) {
      const payload = await readPayload(response)
      throw new PortalApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return response.blob()
  }

  async function requestJSON<T>(method: 'POST' | 'PUT' | 'DELETE', path: string, body?: unknown): Promise<T> {
    const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
    const values = headers('application/json')
    if (body !== undefined) {
      values.set('Content-Type', 'application/json')
    }
    let response: Response
    try {
      response = await fetchImpl(`${baseURL}${path}`, {
        method,
        headers: values,
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      })
    } catch {
      throw new PortalApiError(0, 'network')
    }
    if (response.status === 204) {
      return undefined as T
    }
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new PortalApiError(response.status, errorMessage(payload, response.status), payload)
    }
    return payload as T
  }

  return {
    listCustomerInvoices(slug) {
      return request<PortalInvoiceListResponse>(portalPath('customer', slug, 'invoices'))
    },

    getCustomerInvoice(slug, id) {
      return request<PortalInvoiceDetail>(portalPath('customer', slug, `invoices/${encodeURIComponent(String(id))}`))
    },

    getCustomerStatement(slug, start, end) {
      const params = new URLSearchParams()
      if (start) params.set('start', start)
      if (end) params.set('end', end)
      const query = params.toString()
      return request<PortalStatement>(portalPath('customer', slug, `statement${query ? `?${query}` : ''}`))
    },

    customerInvoicePDF(slug, id) {
      return requestBlob(portalPath('customer', slug, `invoices/${encodeURIComponent(String(id))}/pdf`))
    },

    customerStatementPDF(slug, start, end) {
      const params = new URLSearchParams({ start, end })
      return requestBlob(portalPath('customer', slug, `statement/pdf?${params.toString()}`))
    },

    listEmployeePayStubs(slug) {
      return request<PortalPayStubListResponse>(
        portalPath('employee', slug, 'pay-stubs'),
      )
    },

    employeeDashboard(slug) {
      return request<EmployeePortalDashboard>(portalPath('employee', slug, ''))
    },

    employeeInfo(slug) {
      return request<EmployeeInfo>(portalPath('employee', slug, 'info'))
    },

    updateEmployeeInfo(slug, payload) {
      return requestJSON<EmployeeInfo>('PUT', portalPath('employee', slug, 'info'), payload)
    },

    employeePasswordSignIn(slug, email, password) {
      return requestJSON<EmployeePasswordSignInResponse>(
        'POST',
        portalPath('employee', slug, 'password-sign-in'),
        { email, password },
      )
    },

    setEmployeePassword(slug, payload) {
      return requestJSON<EmployeePasswordChangeResponse>(
        'PUT',
        portalPath('employee', slug, 'password'),
        payload,
      )
    },

    employeeTime(slug) {
      return request<EmployeeTimePage>(portalPath('employee', slug, 'time'))
    },

    createEmployeeTime(slug, payload) {
      return requestJSON<EmployeeTimeEntry>('POST', portalPath('employee', slug, 'time'), payload)
    },

    updateEmployeeTime(slug, id, payload) {
      return requestJSON<EmployeeTimeEntry>(
        'PUT',
        portalPath('employee', slug, `time/${encodeURIComponent(String(id))}`),
        payload,
      )
    },

    deleteEmployeeTime(slug, id) {
      return requestJSON<void>('DELETE', portalPath('employee', slug, `time/${encodeURIComponent(String(id))}`))
    },

    employeeTimeHistory(slug, id) {
      return request<{ items: EmployeeTimeHistoryItem[] }>(
        portalPath('employee', slug, `time/${encodeURIComponent(String(id))}/history`),
      )
    },

    employeeTimeOff(slug, from, to) {
      const params = new URLSearchParams()
      if (from) params.set('from', from)
      if (to) params.set('to', to)
      const query = params.toString()
      return request<EmployeeTimeOffPage>(portalPath('employee', slug, `time-off${query ? `?${query}` : ''}`))
    },

    submitEmployeeTimeOff(slug, payload) {
      return requestJSON<EmployeeTimeOffRequest>('POST', portalPath('employee', slug, 'time-off'), payload)
    },

    cancelEmployeeTimeOff(slug, id) {
      return requestJSON<EmployeeTimeOffRequest>(
        'POST',
        portalPath('employee', slug, `time-off/${encodeURIComponent(String(id))}/cancel`),
        {},
      )
    },

    employeePayStubPDF(slug, id) {
      return requestBlob(portalPath('employee', slug, `pay-stubs/${encodeURIComponent(String(id))}/pdf`))
    },

    logoutEmployee(slug) {
      return requestJSON<void>('POST', portalPath('employee', slug, 'logout'), {})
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
  return `Portal request failed (${status}).`
}
