import { describe, expect, it } from 'vitest'
import { CompanyApiError, createCompanyApi } from '@/companies/api'

function jsonResponse(status: number, body: unknown): Response {
  const text = body === null ? '' : JSON.stringify(body)
  return new Response(text, { status, headers: { 'Content-Type': 'application/json' } })
}

const company = {
  id: 'co-1',
  name: 'Cedar Ridge Trading',
  slug: 'cedar-ridge-trading',
  country: 'US',
  region: 'WA',
  currency_code: 'USD',
  fiscal_year_start_month: 1,
  timezone: 'America/Los_Angeles',
  accounting_basis: 'accrual',
  setup_completed_at: '2026-11-28T00:00:00Z',
  updated: '2026-11-28 00:00:00.000Z',
  capabilities: { form_1099: true, vendor_1099_tracking: true },
}

describe('company API client', () => {
  it('creates a company and sends setup options as a staff request', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createCompanyApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (String(input).endsWith('/company-setup')) {
          return jsonResponse(200, { country: 'US', country_label: 'United States' })
        }
        return jsonResponse(201, { ...company, next: '/cedar-ridge-trading/dashboard' })
      },
    })

    const options = await api.setupOptions()
    const created = await api.createCompany({
      name: 'Cedar Ridge Trading',
      region: 'WA',
      currency_code: 'USD',
      fiscal_year_start_month: 1,
      timezone: 'America/Los_Angeles',
      accounting_basis: 'accrual',
      start_mode: 'fresh',
      start_date: '2026-01-01',
    })

    expect(options.country).toBe('US')
    expect(created.slug).toBe('cedar-ridge-trading')
    expect(created.next).toBe('/cedar-ridge-trading/dashboard')
    expect(new URL(calls[0].url, 'http://local').pathname).toBe('/api/lineledger/company-setup')
    expect(calls[0].init?.method).toBeUndefined()
    expect(new Headers(calls[0].init?.headers).get('Authorization')).toBe('Bearer staff-token')
    expect(new URL(calls[1].url, 'http://local').pathname).toBe('/api/lineledger/companies')
    expect(calls[1].init?.method).toBe('POST')
    expect(calls[1].init?.body).toBe(
      JSON.stringify({
        name: 'Cedar Ridge Trading',
        region: 'WA',
        currency_code: 'USD',
        fiscal_year_start_month: 1,
        timezone: 'America/Los_Angeles',
        accounting_basis: 'accrual',
        start_mode: 'fresh',
        start_date: '2026-01-01',
      }),
    )
  })

  it('loads and saves settings with the edit lease headers', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createCompanyApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        return jsonResponse(200, { ...company, lock_date: '', warn_date: '2026-02-28' })
      },
    })

    const settings = await api.getSettings('acme co')
    const saved = await api.updateSettings(
      'acme co',
      { name: 'Acme Holding', expected_updated: settings.updated },
      { token: 'lease-token', version: 'lease-version' },
    )

    expect(settings.lock_date).toBe('')
    expect(saved.warn_date).toBe('2026-02-28')
    expect(new URL(calls[0].url, 'http://local').pathname).toBe('/api/lineledger/companies/acme%20co/settings')
    expect(calls[1].init?.method).toBe('PUT')
    const headers = new Headers(calls[1].init?.headers)
    expect(headers.get('X-Edit-Lock-Token')).toBe('lease-token')
    expect(headers.get('X-Edit-Lock-Version')).toBe('lease-version')
    expect(calls[1].init?.body).toBe(JSON.stringify({ name: 'Acme Holding', expected_updated: settings.updated }))
  })

  it('exposes Laravel-style field errors on a 422', async () => {
    const api = createCompanyApi({
      fetchImpl: async () =>
        jsonResponse(422, {
          message: 'The given data was invalid.',
          errors: { name: ['This company name is reserved and cannot be used.'] },
        }),
    })
    await expect(api.createCompany({ name: 'Settings' })).rejects.toMatchObject({
      status: 422,
      fields: { name: ['This company name is reserved and cannot be used.'] },
    })
    await expect(api.createCompany({ name: 'Settings' })).rejects.toBeInstanceOf(CompanyApiError)
  })

  it('surfaces a stale settings conflict', async () => {
    const api = createCompanyApi({
      fetchImpl: async () => jsonResponse(409, { message: 'The company changed since you opened it. Reload before saving.' }),
    })
    await expect(api.updateSettings('acme', { expected_updated: 'old' })).rejects.toMatchObject({
      status: 409,
      message: 'The company changed since you opened it. Reload before saving.',
    })
  })
})
