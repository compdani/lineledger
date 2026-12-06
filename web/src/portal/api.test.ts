import { afterEach, describe, expect, it } from 'vitest'
import { createAudienceClients, resetClients, useClients } from '@/auth/clients'
import { MemoryStorage } from '@/auth/session-store'
import { tokenWithExp } from '@/auth/testing'
import { PortalApiError, createPortalApi } from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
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

afterEach(() => {
  resetClients()
})

const BASE = '/api/lineledger/portal'

describe('portal API client', () => {
  it('lists a customer invoices projection with the portal token', async () => {
    const invoice = {
      id: 41,
      invoice_no: 'INV-1001',
      invoice_date: '2026-03-01',
      due_date: '2026-03-31',
      status: 'posted',
      subtotal_cents: 100000,
      tax_cents: 14975,
      total_cents: 114975,
      amount_paid_cents: 50000,
      reconciled_cents: 1000,
      balance_cents: 63975,
      currency_code: 'USD',
      open: true,
      memo: 'March services',
    }
    const { calls, fetchImpl } = installFetch(() => jsonResponse({ items: [invoice] }))
    const api = createPortalApi('customer', { fetchImpl, token: () => 'customer-token' })

    const page = await api.listCustomerInvoices('acme')

    expect(page.items[0].invoice_no).toBe('INV-1001')
    expect(page.items[0].amount_paid_cents).toBe(50000)
    expect(page.items[0].reconciled_cents).toBe(1000)
    expect(page.items[0].balance_cents).toBe(63975)
    expect(calls[0].url).toBe(`${BASE}/customer/acme/invoices`)
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('accept')).toBe('application/json')
    expect(calls[0].headers.get('authorization')).toBe('Bearer customer-token')
  })

  it('lists an employee pay stubs projection with exact cents and hours', async () => {
    const stub = {
      id: 12,
      pay_run_id: 7,
      pay_run_no: 'PR-000007',
      period_start: '2026-03-01',
      period_end: '2026-03-14',
      pay_date: '2026-03-20',
      hours: '80',
      regular_pay_cents: 320000,
      vacation_pay_cents: 12800,
      gross_cents: 332800,
      tax_withheld_cents: 0,
      employee_deductions_cents: 0,
      net_pay_cents: 230300,
    }
    const { calls, fetchImpl } = installFetch(() => jsonResponse({ items: [stub] }))
    const api = createPortalApi('employee', { fetchImpl, token: () => 'employee-token' })

    const page = await api.listEmployeePayStubs('acme')

    expect(page.items[0].pay_run_no).toBe('PR-000007')
    expect(page.items[0].hours).toBe('80')
    expect(page.items[0].net_pay_cents).toBe(230300)
    expect(calls[0].url).toBe(`${BASE}/employee/acme/pay-stubs`)
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('authorization')).toBe('Bearer employee-token')
  })

  it('defaults the token to the audience PocketBase session', async () => {
    const clients = createAudienceClients('http://line.test', new MemoryStorage())
    useClients(clients)
    clients.employee.authStore.save(tokenWithExp(3600))
    const { calls, fetchImpl } = installFetch(() => jsonResponse({ items: [] }))

    const api = createPortalApi('employee', { fetchImpl, baseUrl: 'http://line.test' })
    await api.listEmployeePayStubs('acme')

    expect(calls[0].url).toBe(`http://line.test${BASE}/employee/acme/pay-stubs`)
    expect(calls[0].headers.get('authorization')).toBe(
      `Bearer ${clients.employee.authStore.token}`,
    )
  })

  it('surfaces server messages and network failures', async () => {
    const denied = createPortalApi('customer', {
      token: () => 'customer-token',
      fetchImpl: installFetch(() => jsonResponse({ message: 'This link is not yours.' }, 403))
        .fetchImpl,
    })
    const error = await denied.listCustomerInvoices('acme').catch((err: unknown) => err)
    expect(error).toBeInstanceOf(PortalApiError)
    expect((error as PortalApiError).status).toBe(403)
    expect((error as PortalApiError).message).toBe('This link is not yours.')

    const offline = createPortalApi('employee', {
      token: () => 'employee-token',
      fetchImpl: (async () => {
        throw new Error('offline')
      }) as typeof fetch,
    })
    const networkError = await offline.listEmployeePayStubs('acme').catch((err: unknown) => err)
    expect(networkError).toBeInstanceOf(PortalApiError)
    expect((networkError as PortalApiError).status).toBe(0)
  })

  it('loads an invoice detail, the statement and their PDFs', async () => {
    const { calls, fetchImpl } = installFetch((call) => {
      if (call.url.includes('/pdf')) {
        return new Response(new Blob(['%PDF-1.4'], { type: 'application/pdf' }), {
          status: 200,
          headers: { 'content-type': 'application/pdf' },
        })
      }
      return jsonResponse({ id: 41, invoice_no: 'INV-1001', lines: [], start: '2026-01-01', end: '2026-12-31' })
    })
    const api = createPortalApi('customer', { fetchImpl, token: () => 'customer-token' })

    await api.getCustomerInvoice('acme', 41)
    await api.getCustomerStatement('acme', '2026-01-01', '2026-12-31')
    const invoicePDF = await api.customerInvoicePDF('acme', 41)
    const statementPDF = await api.customerStatementPDF('acme', '2026-01-01', '2026-12-31')

    expect(calls[0].url).toBe(`${BASE}/customer/acme/invoices/41`)
    expect(calls[1].url).toBe(`${BASE}/customer/acme/statement?start=2026-01-01&end=2026-12-31`)
    expect(calls[2].url).toBe(`${BASE}/customer/acme/invoices/41/pdf`)
    expect(calls[2].headers.get('accept')).toBe('application/pdf')
    expect(calls[3].url).toBe(`${BASE}/customer/acme/statement/pdf?start=2026-01-01&end=2026-12-31`)
    expect(invoicePDF.type).toBe('application/pdf')
    expect(statementPDF.type).toBe('application/pdf')
  })

  it('defaults the statement range by omitting empty query values', async () => {
    const { calls, fetchImpl } = installFetch(() => jsonResponse({ lines: [] }))
    const api = createPortalApi('customer', { fetchImpl, token: () => 'customer-token' })

    await api.getCustomerStatement('acme')

    expect(calls[0].url).toBe(`${BASE}/customer/acme/statement`)
  })
})

describe('employee portal API client', () => {
  it('uses the employee base path and JSON methods for self-service', async () => {
    const { calls, fetchImpl } = installFetch(() => jsonResponse({ ok: true }))
    const api = createPortalApi('employee', { fetchImpl, token: () => 'employee-token' })

    await api.employeeDashboard('acme')
    await api.updateEmployeeInfo('acme', {
      billing_line1: '1 Main',
      billing_line2: '',
      billing_city: 'Austin',
      billing_region: 'TX',
      billing_postal_code: '78701',
      billing_country: 'US',
      version: 'v1',
    })
    await api.createEmployeeTime('acme', {
      date_worked: '2026-03-09',
      hours: '8',
      pay_code: 'regular',
      description: '',
      billable: false,
    })
    await api.employeeTimeHistory('acme', 21)
    await api.submitEmployeeTimeOff('acme', {
      time_off_policy_id: 5,
      start_date: '2026-03-23',
      end_date: '2026-03-24',
      hours_per_day: '8',
      note: '',
    })
    await api.cancelEmployeeTimeOff('acme', 31)
    await api.logoutEmployee('acme')

    expect(calls.map((call) => `${call.method} ${call.url}`)).toEqual([
      `GET ${BASE}/employee/acme`,
      `PUT ${BASE}/employee/acme/info`,
      `POST ${BASE}/employee/acme/time`,
      `GET ${BASE}/employee/acme/time/21/history`,
      `POST ${BASE}/employee/acme/time-off`,
      `POST ${BASE}/employee/acme/time-off/31/cancel`,
      `POST ${BASE}/employee/acme/logout`,
    ])
    expect(calls[0].headers.get('Authorization')).toBe('Bearer employee-token')
    expect(calls[1].headers.get('Content-Type')).toBe('application/json')
  })
})
