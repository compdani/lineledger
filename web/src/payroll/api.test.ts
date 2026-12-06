import { describe, expect, it } from 'vitest'
import {
  PAY_FREQUENCIES,
  PayrollApiError,
  createPayrollApi,
  type PayRunResult,
  type PayrollApi,
} from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
  body: unknown
}

function installFetch(
  respond: (call: CapturedCall) => Response,
): { calls: CapturedCall[]; fetchImpl: typeof fetch } {
  const calls: CapturedCall[] = []
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const call: CapturedCall = {
      url: String(input),
      method: (init?.method ?? 'GET').toUpperCase(),
      headers: new Headers(init?.headers),
      body: init?.body,
    }
    calls.push(call)
    return respond(call)
  }) as typeof fetch
  return { calls, fetchImpl }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  })
}

function client(respond: (call: CapturedCall) => Response): {
  api: PayrollApi
  calls: CapturedCall[]
} {
  const { calls, fetchImpl } = installFetch(respond)
  const api = createPayrollApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls }
}

const BASE = '/api/lineledger/companies/acme'

function payRun(id: number, overrides: Partial<PayRunResult> = {}): PayRunResult {
  return {
    id,
    pay_run_no: `PR-${String(id).padStart(6, '0')}`,
    pay_frequency: 'biweekly',
    period_start: '2026-03-01',
    period_end: '2026-03-14',
    pay_date: '2026-03-20',
    status: 'draft',
    gross_cents: 400000,
    employee_deductions_cents: 80000,
    net_cents: 320000,
    employer_contributions_cents: 30000,
    updated: '2026-03-20 00:00:00.000Z',
    items: [],
    ...overrides,
  }
}

describe('payroll API client', () => {
  it('saves an employee profile with a tax ID and never exposes it in the result', async () => {
    const { api, calls } = client(() =>
      jsonResponse({
        id: 7,
        contact_id: 22,
        pay_frequency: 'biweekly',
        pay_type: 'salary',
        rate_cents: 250000,
        vacation_rate_bps: 400,
        has_tax_id: true,
        active: true,
      }),
    )

    const result = await api.saveEmployeePayrollProfile('acme', {
      contact_id: 22,
      pay_frequency: 'biweekly',
      pay_type: 'salary',
      rate_cents: 250000,
      vacation_rate_bps: 400,
      tax_id: 'TEST-ID-042',
      active: true,
    })

    expect(result.has_tax_id).toBe(true)
    expect(result).not.toHaveProperty('tax_id')
    expect(calls[0].url).toBe(`${BASE}/payroll/profiles`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('content-type')).toBe('application/json')
    expect(JSON.parse(String(calls[0].body))).toMatchObject({
      contact_id: 22,
      tax_id: 'TEST-ID-042',
      vacation_rate_bps: 400,
    })
  })

  it('lists pay runs from the payroll collection', async () => {
    const { api, calls } = client(() =>
      jsonResponse({ items: [payRun(1), payRun(2, { status: 'posted' })] }),
    )

    const page = await api.listPayRuns('acme')

    expect(page.items.map((row) => row.id)).toEqual([1, 2])
    expect(calls[0].url).toBe(`${BASE}/payroll/pay-runs`)
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
  })

  it('creates and calculates a pay run with employee hours or regular pay', async () => {
    const { api, calls } = client(() => jsonResponse(payRun(11), 201))

    const result = await api.createPayRun('acme', {
      pay_frequency: 'biweekly',
      period_start: '2026-03-01',
      period_end: '2026-03-14',
      pay_date: '2026-03-20',
      items: [
        { contact_id: 22, hours: '80' },
        { contact_id: 23, regular_pay_cents: 200000 },
      ],
    })

    expect(result.id).toBe(11)
    expect(calls[0].url).toBe(`${BASE}/payroll/pay-runs`)
    expect(calls[0].method).toBe('POST')
    expect(JSON.parse(String(calls[0].body))).toEqual({
      pay_frequency: 'biweekly',
      period_start: '2026-03-01',
      period_end: '2026-03-14',
      pay_date: '2026-03-20',
      items: [
        { contact_id: 22, hours: '80' },
        { contact_id: 23, regular_pay_cents: 200000 },
      ],
    })
  })

  it('posts a pay run with wages, employer tax, liability, and clearing accounts', async () => {
    const { api, calls } = client(() => jsonResponse(payRun(11, { status: 'posted' })))

    const result = await api.postPayRun('acme', 11, {
      wages_expense_account_id: 40,
      employer_tax_expense_account_id: 41,
      income_tax_payable_account_id: 52,
      net_pay_clearing_account_id: 10,
    })

    expect(result.status).toBe('posted')
    expect(calls[0].url).toBe(`${BASE}/payroll/pay-runs/11/actions/post`)
    expect(calls[0].method).toBe('POST')
    expect(JSON.parse(String(calls[0].body))).toEqual({
      wages_expense_account_id: 40,
      employer_tax_expense_account_id: 41,
      income_tax_payable_account_id: 52,
      net_pay_clearing_account_id: 10,
    })
  })

  it('voids a pay run without a request body', async () => {
    const { api, calls } = client(() => jsonResponse(payRun(11, { status: 'voided' })))

    await api.voidPayRun('acme', 11)

    expect(calls[0].url).toBe(`${BASE}/payroll/pay-runs/11/actions/void`)
    expect(calls[0].method).toBe('POST')
    expect(calls[0].body).toBeUndefined()
    expect(calls[0].headers.get('content-type')).toBeNull()
  })
})

describe('tax API client', () => {
  it('lists and creates tax agencies', async () => {
    const { api, calls } = client((call) =>
      call.method === 'POST'
        ? jsonResponse(
            { id: 4, name: 'State Revenue', registration_number: '123', liability_account_id: 50, is_active: true },
            201,
          )
        : jsonResponse({
            items: [
              { id: 3, name: 'City Revenue', registration_number: '', liability_account_id: 51, is_active: true },
            ],
          }),
    )

    const page = await api.listTaxAgencies('acme')
    expect(page.items[0].name).toBe('City Revenue')
    expect(page.items[0].is_active).toBe(true)
    expect(calls[0].url).toBe(`${BASE}/tax-agencies`)
    expect(calls[0].method).toBe('GET')

    const created = await api.createTaxAgency('acme', {
      name: 'State Revenue',
      registration_number: '123',
      liability_account_id: 50,
      is_active: true,
    })
    expect(created.id).toBe(4)
    expect(calls[1].url).toBe(`${BASE}/tax-agencies`)
    expect(calls[1].method).toBe('POST')
    expect(JSON.parse(String(calls[1].body))).toEqual({
      name: 'State Revenue',
      registration_number: '123',
      liability_account_id: 50,
      is_active: true,
    })
  })

  it('lists and creates tax codes with recoverability', async () => {
    const { api, calls } = client((call) =>
      call.method === 'POST'
        ? jsonResponse(
            {
              id: 9,
              tax_agency_id: 3,
              code: 'GST',
              name: 'GST',
              rate: '5.0000',
              is_recoverable: true,
              is_active: true,
            },
            201,
          )
        : jsonResponse({
            items: [
              {
                id: 8,
                tax_agency_id: 3,
                code: 'QST',
                name: 'QST',
                rate: '9.975',
                is_recoverable: true,
                is_active: true,
              },
            ],
          }),
    )

    const page = await api.listTaxCodes('acme')
    expect(page.items[0].rate).toBe('9.975')
    expect(page.items[0].is_active).toBe(true)
    expect(calls[0].url).toBe(`${BASE}/tax-codes`)

    await api.createTaxCode('acme', {
      tax_agency_id: 3,
      code: 'GST',
      name: 'GST',
      rate: '5.0000',
      is_recoverable: true,
      is_active: true,
    })
    expect(calls[1].url).toBe(`${BASE}/tax-codes`)
    expect(JSON.parse(String(calls[1].body))).toEqual({
      tax_agency_id: 3,
      code: 'GST',
      name: 'GST',
      rate: '5.0000',
      is_recoverable: true,
      is_active: true,
    })
  })

  it('lists, prepares, files, and voids tax returns', async () => {
    const taxReturn = {
      id: 15,
      tax_agency_id: 3,
      period_start: '2026-01-01',
      period_end: '2026-03-31',
      status: 'prepared',
      sales_tax_cents: 150000,
      input_tax_cents: 40000,
      adjustments_cents: 0,
      net_tax_cents: 110000,
      notes: '',
      journal_entry_id: 0,
      filed_at: '',
    }
    const { api, calls } = client((call) => {
      if (call.url.includes('/actions/file')) {
        return jsonResponse({ ...taxReturn, status: 'filed', filed_at: '2026-04-15 12:00:00.000Z' })
      }
      if (call.url.includes('/actions/void')) {
        return jsonResponse({ ...taxReturn, status: 'voided' })
      }
      if (call.method === 'POST') {
        return jsonResponse(taxReturn, 201)
      }
      return jsonResponse({ items: [taxReturn] })
    })

    const page = await api.listTaxReturns('acme')
    expect(page.items[0].net_tax_cents).toBe(110000)
    expect(calls[0].url).toBe(`${BASE}/tax-returns`)

    const created = await api.createTaxReturn('acme', {
      tax_agency_id: 3,
      period_start: '2026-01-01',
      period_end: '2026-03-31',
      adjustments_cents: 0,
      notes: 'Q1',
    })
    expect(created.id).toBe(15)
    expect(calls[1].url).toBe(`${BASE}/tax-returns/drafts`)
    expect(calls[1].method).toBe('POST')
    expect(JSON.parse(String(calls[1].body))).toEqual({
      tax_agency_id: 3,
      period_start: '2026-01-01',
      period_end: '2026-03-31',
      adjustments_cents: 0,
      notes: 'Q1',
    })

    const filed = await api.fileTaxReturn('acme', 15, { settlement_account_id: 50 })
    expect(filed.status).toBe('filed')
    expect(calls[2].url).toBe(`${BASE}/tax-returns/15/actions/file`)
    expect(JSON.parse(String(calls[2].body))).toEqual({ settlement_account_id: 50 })

    const voided = await api.voidTaxReturn('acme', 15)
    expect(voided.status).toBe('voided')
    expect(calls[3].url).toBe(`${BASE}/tax-returns/15/actions/void`)
    expect(calls[3].body).toBeUndefined()
  })

  it('loads payroll profiles and recurring items', async () => {
    const { api, calls } = client(() => jsonResponse({ items: [] }))

    await api.listEmployeeProfiles('acme')
    expect(calls[0].url).toBe(`${BASE}/payroll/profiles`)

    await api.getEmployeeProfile('acme', 22)
    expect(calls[1].url).toBe(`${BASE}/payroll/profiles/22`)

    await api.listPayrollRecurringItems('acme', 22)
    expect(calls[2].url).toBe(`${BASE}/payroll/profiles/22/recurring-items`)

  })

  it('issues payroll cheques from a starting number and bank account', async () => {
    const { api, calls } = client(() =>
      jsonResponse({ items: [{ id: 9, cheque_no: '9001', status: 'posted' }] }, 201),
    )

    const result = await api.issuePayrollCheques('acme', 11, {
      starting_cheque_number: 9001,
      bank_account_id: 10,
    })

    expect(result.items[0].cheque_no).toBe('9001')
    expect(calls[0].url).toBe(`${BASE}/payroll/pay-runs/11/actions/issue-cheques`)
    expect(calls[0].method).toBe('POST')
    expect(JSON.parse(String(calls[0].body))).toEqual({
      starting_cheque_number: 9001,
      bank_account_id: 10,
    })
  })

  it('surfaces server validation messages and network failures', async () => {
    const conflict = client(() => jsonResponse({ message: 'The pay run was already posted.' }, 409))
    const error = await conflict.api
      .postPayRun('acme', 11, {
        wages_expense_account_id: 40,
        employer_tax_expense_account_id: 41,
        net_pay_clearing_account_id: 10,
      })
      .catch((err: unknown) => err)
    expect(error).toBeInstanceOf(PayrollApiError)
    expect((error as PayrollApiError).status).toBe(409)
    expect((error as PayrollApiError).message).toBe('The pay run was already posted.')

    const offline = createPayrollApi({
      token: () => 'staff-token',
      fetchImpl: (async () => {
        throw new Error('offline')
      }) as typeof fetch,
    })
    const networkError = await offline.listPayRuns('acme').catch((err: unknown) => err)
    expect(networkError).toBeInstanceOf(PayrollApiError)
    expect((networkError as PayrollApiError).status).toBe(0)
  })

  it('bills time, reads its history and loads the payroll profile pickers', async () => {
    const { api, calls } = client((call) => {
      if (call.url.endsWith('/time-entries/bill')) {
        return jsonResponse({ id: 77, status: 'draft', contact_id: 31, total_cents: 93750 })
      }
      if (call.url.endsWith('/time-entries/9/history')) {
        return jsonResponse({ items: [{ sequence: 1, action: 'time_entry.created', label: 'Created', actor: 'Pat', recorded_at: '2026-06-02 08:00', payload: {} }] })
      }
      return jsonResponse({ members: [{ user_id: 'u1', name: 'Pat', email: 'pat@example.test' }], time_off_policies: [] })
    })
    const invoice = await api.billTimeEntries('acme', 31)
    expect(invoice.id).toBe(77)
    expect(calls[0]).toMatchObject({ url: `${BASE}/payroll/time-entries/bill`, method: 'POST' })
    expect(JSON.parse(String(calls[0].body))).toEqual({ customer_id: 31 })
    const history = await api.timeEntryHistory('acme', 9)
    expect(history.items[0].label).toBe('Created')
    expect(calls[1].url).toBe(`${BASE}/payroll/time-entries/9/history`)
    const options = await api.payrollProfileOptions('acme')
    expect(options.members[0].user_id).toBe('u1')
    expect(calls[2].url).toBe(`${BASE}/payroll/profile-options`)
  })
})

describe('payroll and tax constants', () => {
  it('offers every supported pay frequency', () => {
    expect(PAY_FREQUENCIES).toEqual(['weekly', 'biweekly', 'semi_monthly', 'monthly'])
  })

})
