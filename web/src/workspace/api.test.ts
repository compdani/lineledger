import { describe, expect, it } from 'vitest'
import { WorkspaceApiError, createWorkspaceApi } from './api'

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

const BASE = '/api/lineledger/companies/acme'

describe('workspace API', () => {
  it('loads the dashboard, navigation and encoded search with the staff bearer token', async () => {
    const { calls, fetchImpl } = installFetch((call) => jsonResponse(
      call.url.includes('/search')
        ? { query: 'a b', groups: [] }
        : call.url.endsWith('/navigation')
          ? { groups: [] }
          : {
              as_of: '2026-11-28',
              currency_code: 'USD',
              sections: {},
              recent: [],
              shortcuts: [],
            },
    ))
    const api = createWorkspaceApi(fetchImpl, () => 'staff-token')

    await api.dashboard('acme')
    await api.navigation('acme')
    await api.search('acme', 'a b')

    expect(calls.map((call) => [call.method, call.url])).toEqual([
      ['GET', `${BASE}/dashboard`],
      ['GET', `${BASE}/navigation`],
      ['GET', `${BASE}/search?q=a%20b`],
    ])
    for (const call of calls) {
      expect(call.headers.get('Authorization')).toBe('Bearer staff-token')
      expect(call.headers.get('Accept')).toBe('application/json')
    }
  })

  it('posts the banner dismissal without a JSON body and surfaces server messages', async () => {
    const { calls, fetchImpl } = installFetch((call) => {
      if (call.url.endsWith('/dismiss-import-banner')) return new Response(null, { status: 204 })
      return jsonResponse({ message: 'You are not authorized.' }, 403)
    })
    const api = createWorkspaceApi(fetchImpl, () => 'staff-token')

    await api.dismissImportBanner('acme')
    expect(calls[0]).toMatchObject({ method: 'POST', url: `${BASE}/dashboard/actions/dismiss-import-banner` })

    await expect(api.dashboard('acme')).rejects.toMatchObject({ status: 403, message: 'You are not authorized.' })
    await expect(api.dashboard('acme')).rejects.toBeInstanceOf(WorkspaceApiError)
  })
})
