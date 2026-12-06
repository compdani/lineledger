import { afterEach, describe, expect, it, vi } from 'vitest'
import { PortalStaffApiError, createPortalStaffApi } from './staffApi'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
  body: string
}

function installFetch(respond: (call: CapturedCall) => Response) {
  const calls: CapturedCall[] = []
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const call: CapturedCall = {
      url: String(input),
      method: (init?.method ?? 'GET').toUpperCase(),
      headers: new Headers(init?.headers),
      body: typeof init?.body === 'string' ? init.body : '',
    }
    calls.push(call)
    return respond(call)
  }) as typeof fetch
  return { calls, fetchImpl }
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
}

afterEach(() => vi.clearAllMocks())

describe('staff portal API client', () => {
  it('uses the staff token for enrollment and document email actions', async () => {
    const { calls, fetchImpl } = installFetch((call) => {
      if (call.method === 'DELETE') return new Response(null, { status: 200 })
      if (call.url.endsWith('/statement/email')) return json({ sent: true })
      if (call.url.endsWith('/send-portal')) return json({ sent: true })
      return json({
        audience: 'customer', eligible: true, email: 'buyer@example.test',
        display_name: 'Buyer', status: 'none', payments_enabled: false,
      })
    })
    const api = createPortalStaffApi({ fetchImpl, token: () => 'staff-token' })

    await api.status('acme', 601)
    await api.invite('acme', 601)
    await api.revoke('acme', 601)
    await api.sendInvoice('acme', 8101, { to: 'buyer@example.test', message: 'Thanks' })
    await api.sendStatement('acme', 601, { start: '2026-01-01', end: '2026-12-31' })

    expect(calls.map((call) => `${call.method} ${call.url}`)).toEqual([
      'GET /api/lineledger/companies/acme/contacts/601/portal',
      'POST /api/lineledger/companies/acme/contacts/601/portal/invite',
      'DELETE /api/lineledger/companies/acme/contacts/601/portal',
      'POST /api/lineledger/companies/acme/invoices/8101/actions/send-portal',
      'POST /api/lineledger/companies/acme/customers/601/statement/email',
    ])
    expect(calls[0].headers.get('authorization')).toBe('Bearer staff-token')
    expect(calls[3].headers.get('content-type')).toBe('application/json')
    expect(JSON.parse(calls[3].body)).toEqual({ to: 'buyer@example.test', message: 'Thanks' })
  })

  it('surfaces the server validation message', async () => {
    const { fetchImpl } = installFetch(() => json({ message: 'Add an active customer email address.' }, 400))
    const api = createPortalStaffApi({ fetchImpl, token: () => 'staff-token' })

    const error = await api.invite('acme', 601).catch((err: unknown) => err)

    expect(error).toBeInstanceOf(PortalStaffApiError)
    expect((error as PortalStaffApiError).status).toBe(400)
    expect((error as PortalStaffApiError).message).toBe('Add an active customer email address.')
  })
})
