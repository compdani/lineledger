import { describe, expect, it } from 'vitest'
import { RemindersApiError, createRemindersApi } from './api'

interface CapturedCall {
  url: string
  method: string
  headers: Headers
}

function installFetch(respond: (call: CapturedCall) => Response): {
  calls: CapturedCall[]
  fetchImpl: typeof fetch
} {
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
  return new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
}

const BASE = '/api/lineledger/companies/acme/reminders'

describe('reminders API', () => {
  it('lists with the opted-out flag and posts the three actions', async () => {
    const { calls, fetchImpl } = installFetch((call) => {
      if (call.method === 'GET') return jsonResponse({ as_of: '2026-11-28', currency_code: 'USD', show_opted_out: true, items: [] })
      if (call.url.endsWith('/send')) return jsonResponse({ invoice_id: 51, tier_id: 'tier-14', queued: true, reason: 'queued' })
      return jsonResponse({})
    })
    const api = createRemindersApi(fetchImpl, () => 'staff-token')

    await api.list('acme', true)
    const sent = await api.send('acme', 51)
    await api.snooze('acme', 51)
    await api.disableContact('acme', 42)

    expect(sent.queued).toBe(true)
    expect(calls.map((call) => [call.method, call.url])).toEqual([
      ['GET', `${BASE}?show_opted_out=true`],
      ['POST', `${BASE}/51/send`],
      ['POST', `${BASE}/51/snooze`],
      ['POST', `${BASE}/contacts/42/disable`],
    ])
    for (const call of calls) {
      expect(call.headers.get('Authorization')).toBe('Bearer staff-token')
    }
  })

  it('surfaces server validation messages', async () => {
    const { fetchImpl } = installFetch(() => jsonResponse({ message: 'No reminder is due for this invoice.' }, 400))
    const api = createRemindersApi(fetchImpl, () => 'staff-token')

    await expect(api.send('acme', 51)).rejects.toMatchObject({
      status: 400,
      message: 'No reminder is due for this invoice.',
    })
    await expect(api.send('acme', 51)).rejects.toBeInstanceOf(RemindersApiError)
  })
})
