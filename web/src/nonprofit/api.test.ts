import { describe, expect, it, vi } from 'vitest'
import { createNonprofitApi, NonprofitApiError } from './api'

function response(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

describe('nonprofit API client', () => {
  it('posts a donation as one JSON object and sends lease headers', async () => {
    const fetchImpl = vi.fn(async () => response({ id: 1, donation_no: 'DON-000001' }))
    const api = createNonprofitApi({ fetchImpl, token: () => 'token-1' })
    await api.donations.update(
      'acme',
      1,
      {
        contact_id: 5,
        gift_type: 'cash',
        donation_date: '2026-03-01',
        amount_cents: 20000,
        is_restricted: false,
        fund_id: null,
        restriction_note: '',
        deposit_to_account_id: 2,
        revenue_account_id: 3,
        deferred_account_id: null,
        notes: '',
      },
      { token: 'lease', version: 'v1' },
    )
    const [, init] = fetchImpl.mock.calls[0] as unknown as [string, RequestInit]
    const headers = new Headers(init.headers)
    expect(headers.get('Authorization')).toBe('Bearer token-1')
    expect(headers.get('X-Edit-Lock-Token')).toBe('lease')
    expect(headers.get('X-Edit-Lock-Version')).toBe('v1')
    expect(typeof init.body).toBe('string')
    const body = JSON.parse(String(init.body))
    expect(body.amount_cents).toBe(20000)
    expect(body.deposit_to_account_id).toBe(2)
  })

  it('creates a member with a nested new contact', async () => {
    const fetchImpl = vi.fn(async () => response({ id: 9, member_no: 'MEM-000009' }, 201))
    const api = createNonprofitApi({ fetchImpl, token: () => null })
    await api.members.create(
      'acme',
      {
        contact_id: 0,
        membership_level_id: 1,
        joined_on: '2026-01-01',
        started_on: '2026-01-01',
        expires_on: '',
        dues_cents: null,
        auto_renew: true,
        notes: '',
        is_active: true,
      },
      {
        display_name: 'New Member',
        company_name: '',
        email: '',
        phone: '',
        billing_line1: '',
        billing_line2: '',
        billing_city: '',
        billing_region: '',
        billing_postal_code: '',
        billing_country: 'US',
        is_customer: true,
        active: true,
      },
    )
    const [url, init] = fetchImpl.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/api/lineledger/companies/acme/membership-members')
    const body = JSON.parse(String(init.body))
    expect(body.new_contact.display_name).toBe('New Member')
    expect(body.membership_level_id).toBe(1)
  })

  it('surfaces the server message and status', async () => {
    const fetchImpl = vi.fn(async () => response({ message: 'Membership is not enabled for this company.' }, 403))
    const api = createNonprofitApi({ fetchImpl, token: () => null })
    await expect(api.members.list('acme')).rejects.toMatchObject({
      name: 'NonprofitApiError',
      status: 403,
      message: 'Membership is not enabled for this company.',
    })
    await expect(api.levels.list('acme')).rejects.toBeInstanceOf(NonprofitApiError)
  })
})
