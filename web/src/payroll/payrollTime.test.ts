import { describe, expect, it } from 'vitest'
import { createPayrollApi, type PayrollApi } from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
  body: unknown
}

function client(respond: (call: CapturedCall) => Response): { api: PayrollApi; calls: CapturedCall[] } {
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
  return { api: createPayrollApi({ fetchImpl, token: () => 'staff-token' }), calls }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  })
}

const BASE = '/api/lineledger/companies/acme'

describe('payroll time API client', () => {
  it('lists and saves pay schedules and asks for the next period', async () => {
    const { api, calls } = client((call) => {
      if (call.url.endsWith('/next-period')) {
        return jsonResponse({ period_start: '2025-06-01', period_end: '2025-06-14', pay_date: '2025-06-19' })
      }
      return jsonResponse({ id: 3, name: 'Biweekly', frequency: 'biweekly', periods_per_year: 26, anchor_period_end_date: '2025-01-10', default_pay_offset_days: 5, is_active: true })
    })
    await api.listPaySchedules('acme')
    await api.savePaySchedule('acme', {
      id: 3,
      name: 'Biweekly',
      frequency: 'biweekly',
      anchor_period_end_date: '2025-01-10',
      default_pay_offset_days: 5,
      is_active: true,
    })
    await api.savePaySchedule(
      'acme',
      {
        id: 3,
        name: 'Biweekly',
        frequency: 'biweekly',
        anchor_period_end_date: '2025-01-10',
        default_pay_offset_days: 5,
        is_active: true,
      },
      { token: 'lease-token', version: 'lease-version' },
    )
    expect(calls[2].headers.get('X-Edit-Lock-Token')).toBe('lease-token')
    expect(calls[2].headers.get('X-Edit-Lock-Version')).toBe('lease-version')
    const next = await api.nextPayPeriod('acme', 3)
    expect(next.pay_date).toBe('2025-06-19')
    expect(calls[0].url).toBe(`${BASE}/payroll/schedules`)
    expect(calls[1].method).toBe('POST')
    expect(JSON.parse(String(calls[1].body))).toMatchObject({ id: 3, frequency: 'biweekly' })
    expect(calls[3].url).toBe(`${BASE}/payroll/schedules/3/next-period`)
  })

  it('passes filters to time entries and sends the billable fields exactly', async () => {
    const { api, calls } = client(() => jsonResponse({ items: [], options: {} }))
    await api.listTimeEntries('acme', { status: 'pending', employee: 22, customer: 9, pay_code: 'regular' })
    expect(calls[0].url).toBe(`${BASE}/payroll/time-entries?status=pending&employee=22&customer=9&pay_code=regular`)

    await api.saveTimeEntry('acme', {
      id: 7,
      contact_id: 22,
      date_worked: '2025-06-02',
      hours: '7.5',
      pay_code: 'regular',
      description: 'Client work',
      billable: true,
      customer_id: 9,
      item_id: 4,
      billable_rate_cents: 12500,
      class_id: null,
      location_id: null,
    })
    expect(calls[1].url).toBe(`${BASE}/payroll/time-entries`)
    expect(JSON.parse(String(calls[1].body))).toMatchObject({
      id: 7,
      billable: true,
      customer_id: 9,
      billable_rate_cents: 12500,
    })

    await api.setTimeEntryStatus('acme', [1, 2], 'approved')
    expect(JSON.parse(String(calls[2].body))).toEqual({ ids: [1, 2], status: 'approved' })
    await api.pullTimeEntries('acme', 44)
    expect(calls[3].url).toBe(`${BASE}/payroll/pay-runs/44/actions/pull-time-entries`)
  })

  it('returns pay codes and the payroll-scoped form options', async () => {
    const { api, calls } = client((call) => {
      if (call.url.includes('time-entry-pay-codes')) {
        return jsonResponse({ options: { regular: 'Regular pay', sick: 'Sick' } })
      }
      return jsonResponse({
        employees: [{ id: 1, name: 'Ada' }],
        customers: [],
        items: [{ id: 2, name: 'Consulting', default_price_cents: 12000 }],
        classes: [],
        locations: [],
      })
    })
    expect(await api.timeEntryPayCodes('acme')).toEqual({ options: { regular: 'Regular pay', sick: 'Sick' } })
    expect(await api.timeEntryOptions('acme')).toEqual({
      employees: [{ id: 1, name: 'Ada' }],
      customers: [],
      items: [{ id: 2, name: 'Consulting', default_price_cents: 12000 }],
      classes: [],
      locations: [],
    })
    expect(calls[1].url).toBe(`${BASE}/payroll/time-entry-options`)
  })

  it('saves policies, lists requests with a status group and decides with a note', async () => {
    const { api, calls } = client((call) => {
      if (call.url.includes('/actions/')) {
        return jsonResponse({ id: 8, status: 'approved' })
      }
      if (call.method === 'POST') {
        return jsonResponse({ id: 5, name: 'Personal days' })
      }
      return jsonResponse({ items: [] })
    })
    await api.saveTimeOffPolicy('acme', {
      name: 'Personal days',
      code: '',
      category: 'personal',
      unit: 'hours',
      accrual_method: 'per_pay_period',
      rate_hours: '3.75',
      rate_bp: 0,
      annual_cap_hours: '40.5',
      annual_cap_cents: null,
      carryover_max_hours: null,
      carryover_max_cents: null,
      paid: true,
      is_default: true,
      is_active: true,
    })
    expect(JSON.parse(String(calls[0].body))).toMatchObject({ category: 'personal', rate_hours: '3.75' })

    await api.listTimeOffRequests('acme', {
      status: 'approved,pending,manager_approved',
      from: '2025-06-01',
      to: '2025-06-30',
      employee: 22,
      policy: 5,
    })
    expect(calls[1].url).toBe(
      `${BASE}/payroll/time-off-requests?status=approved%2Cpending%2Cmanager_approved&from=2025-06-01&to=2025-06-30&employee=22&policy=5`,
    )

    await api.decideTimeOffRequest('acme', 8, 'approve', 'Confirmed', false)
    expect(calls[2].url).toBe(`${BASE}/payroll/time-off-requests/8/actions/approve`)
    expect(JSON.parse(String(calls[2].body))).toEqual({ note: 'Confirmed', generate_entries: false })

    await api.timeOffBalanceProjection('acme', 22, 5, 8)
    expect(calls[3].url).toBe(`${BASE}/payroll/time-off-requests/projection?contact=22&policy=5&exclude=8`)
  })
})
