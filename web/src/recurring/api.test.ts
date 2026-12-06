import { describe, expect, it } from 'vitest'
import { RecurringApiError, createRecurringApi } from './api'

interface CapturedCall {
  url: string
  method: string
  body: unknown
  headers: Headers
}

function installFetch(respond: (call: CapturedCall) => Response) {
  const calls: CapturedCall[] = []
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const call: CapturedCall = {
      url: String(input),
      method: (init?.method ?? 'GET').toUpperCase(),
      body: init?.body,
      headers: new Headers(init?.headers),
    }
    calls.push(call)
    return respond(call)
  }) as typeof fetch
  return { calls, fetchImpl }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  })
}

const BASE = '/api/lineledger/companies/acme'

describe('recurring api', () => {
  it('reads journal schedules and writes one by id', async () => {
    const { calls, fetchImpl } = installFetch((call) =>
      call.method === 'GET'
        ? jsonResponse({ items: [] })
        : jsonResponse({ id: 'rj-1' }),
    )
    const api = createRecurringApi({ fetchImpl, token: () => 'staff-token' })

    await api.listJournals('acme')
    await api.updateJournal('acme', 'rj-1', {
      name: 'Rent',
      memo: '',
      frequency: 'monthly',
      day_anchor: 'day_of_month',
      day_of_month: 1,
      start_date: '2026-01-01',
      end_type: 'never',
      end_date: '',
      max_occurrences: 0,
      is_active: false,
      expected_updated: '2026-01-01 00:00:00.000Z',
      lines: [],
    })

    expect(calls[0].url).toBe(`${BASE}/recurring-journal-entries`)
    expect(calls[1].method).toBe('PUT')
    expect(calls[1].url).toBe(`${BASE}/recurring-journal-entries/rj-1`)
    expect(JSON.parse(String(calls[1].body))).toMatchObject({ is_active: false })
  })

  it('sends the edit lease on status, generate and remove actions', async () => {
    const { calls, fetchImpl } = installFetch(() =>
      jsonResponse({ generated: { id: 5, period: '2026-01-01', posted: false }, schedule: { id: 'rj-1' } }),
    )
    const api = createRecurringApi({ fetchImpl, token: () => 'staff-token' })
    const lease = { token: 't'.repeat(40), version: 'v'.repeat(20) }

    await api.pauseJournal('acme', 'rj-1', lease)
    await api.generateDocument('acme', 'invoice', 'rd-1', lease)
    await api.removeDocument('acme', 'bill', 'rd-2', lease)

    for (const call of calls) {
      expect(call.headers.get('X-Edit-Lock-Token')).toBe('t'.repeat(40))
      expect(call.headers.get('X-Edit-Lock-Version')).toBe('v'.repeat(20))
    }
    expect(calls[0].url).toBe(`${BASE}/recurring-journal-entries/rj-1/pause`)
    expect(calls[1].url).toBe(`${BASE}/recurring-documents/invoice/rd-1/generate`)
    expect(calls[2].url).toBe(`${BASE}/recurring-documents/bill/rd-2`)
  })

  it('scopes recurring documents by kind and surfaces the server message', async () => {
    const { calls, fetchImpl } = installFetch(() =>
      jsonResponse({ message: 'Select a vendor.' }, 422),
    )
    const api = createRecurringApi({ fetchImpl, token: () => 'staff-token' })

    await expect(api.listDocuments('acme', 'bill')).rejects.toBeInstanceOf(RecurringApiError)
    expect(calls[0].url).toBe(`${BASE}/recurring-documents/bill`)

    const { calls: deletes, fetchImpl: deleteFetch } = installFetch(() => jsonResponse(null, 204))
    const removeApi = createRecurringApi({ fetchImpl: deleteFetch, token: () => 'staff-token' })
    await removeApi.removeDocument('acme', 'invoice', 'rd-1')
    expect(deletes[0].method).toBe('DELETE')
    expect(deletes[0].url).toBe(`${BASE}/recurring-documents/invoice/rd-1`)
  })
})
