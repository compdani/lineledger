import { describe, expect, it, vi } from 'vitest'
import { createSavedReportsApi } from './saved'
import { createReportGroupsApi } from './groups'

function fakeFetch() {
  return vi.fn<typeof globalThis.fetch>().mockImplementation(async () =>
    new Response(JSON.stringify({ items: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
  )
}

describe('saved reports API', () => {
  it('uses the company-scoped saved report and schedule routes with the bearer token', async () => {
    const fetch = fakeFetch()
    const api = createSavedReportsApi(fetch, () => 'token')

    await api.list('acme', 'memorized')
    expect(fetch.mock.calls[0]?.[0]).toBe('/api/lineledger/companies/acme/reports/memorized')

    await api.create('acme', 'favorites', { report_key: 'reports.cash-flow', settings: {} })
    expect(fetch.mock.calls[1]?.[0]).toBe('/api/lineledger/companies/acme/reports/favorites')
    expect(fetch.mock.calls[1]?.[1]?.method).toBe('POST')
    expect(new Headers(fetch.mock.calls[1]?.[1]?.headers).get('Authorization')).toBe('Bearer token')

    await api.updateSchedule('acme', 'e1', {
      report: 's1',
      recipients: ['board@example.test'],
      frequency: 'monthly',
      start_date: '2026-01-01',
      end_type: 'never',
    })
    expect(fetch.mock.calls[2]?.[0]).toBe('/api/lineledger/companies/acme/reports/email-schedules/e1')
    expect(fetch.mock.calls[2]?.[1]?.method).toBe('PUT')

    await api.history('acme', 'e1')
    expect(fetch.mock.calls[3]?.[0]).toBe('/api/lineledger/companies/acme/reports/email-schedules/e1/history')
  })

  it('deletes a saved report without a response body', async () => {
    const fetch = vi.fn<typeof globalThis.fetch>().mockImplementation(async () => new Response(null, { status: 204 }))
    const api = createSavedReportsApi(fetch, () => '')
    await api.remove('acme', 'memorized', 's1')
    expect(fetch.mock.calls[0]?.[0]).toBe('/api/lineledger/companies/acme/reports/memorized/s1')
    expect(fetch.mock.calls[0]?.[1]?.method).toBe('DELETE')
  })
})

describe('report groups API', () => {
  it('uses the cross-company settings routes', async () => {
    const fetch = fakeFetch()
    const api = createReportGroupsApi(fetch, () => 'token')

    await api.list()
    expect(fetch.mock.calls[0]?.[0]).toBe('/api/lineledger/settings/report-groups')

    await api.get('g1')
    expect(fetch.mock.calls[1]?.[0]).toBe('/api/lineledger/settings/report-groups/g1/edit')

    await api.update('g1', { name: 'Board', companies: ['c1', 'c2'], settings: {} })
    expect(fetch.mock.calls[2]?.[0]).toBe('/api/lineledger/settings/report-groups/g1/edit')
    expect(fetch.mock.calls[2]?.[1]?.method).toBe('PUT')

    await api.remove('g1')
    expect(fetch.mock.calls[3]?.[0]).toBe('/api/lineledger/settings/report-groups/g1')
    expect(fetch.mock.calls[3]?.[1]?.method).toBe('DELETE')
  })
})
