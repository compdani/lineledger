import { describe, expect, it } from 'vitest'
import {
  ContactsApiError,
  createContactsApi,
  type ContactRecord,
  type ContactSavePayload,
  type ContactsApi,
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
  api: ContactsApi
  calls: CapturedCall[]
} {
  const { calls, fetchImpl } = installFetch(respond)
  const api = createContactsApi({ fetchImpl, token: () => 'staff-token' })
  return { api, calls }
}

const BASE = '/api/lineledger/companies/acme'

function contact(id: number, displayName: string, overrides: Partial<ContactRecord> = {}): ContactRecord {
  return {
    id,
    display_name: displayName,
    company_name: '',
    first_name: '',
    last_name: '',
    email: '',
    phone: '',
    tax_number: '',
    is_customer: true,
    is_vendor: false,
    is_employee: false,
    billing_line1: '',
    billing_line2: '',
    billing_city: '',
    billing_region: '',
    billing_postal_code: '',
    billing_country: '',
    shipping_line1: '',
    shipping_line2: '',
    shipping_city: '',
    shipping_region: '',
    shipping_postal_code: '',
    shipping_country: '',
    notes: '',
    active: true,
    created: '2026-01-01 00:00:00.000Z',
    updated: '2026-01-01 00:00:00.000Z',
    ...overrides,
  }
}

function payload(displayName: string): ContactSavePayload {
  const base = contact(0, displayName)
  return {
    display_name: base.display_name,
    company_name: base.company_name,
    first_name: base.first_name,
    last_name: base.last_name,
    email: base.email,
    phone: base.phone,
    tax_number: base.tax_number,
    is_customer: base.is_customer,
    is_vendor: base.is_vendor,
    is_employee: base.is_employee,
    billing_line1: base.billing_line1,
    billing_line2: base.billing_line2,
    billing_city: base.billing_city,
    billing_region: base.billing_region,
    billing_postal_code: base.billing_postal_code,
    billing_country: base.billing_country,
    shipping_line1: base.shipping_line1,
    shipping_line2: base.shipping_line2,
    shipping_city: base.shipping_city,
    shipping_region: base.shipping_region,
    shipping_postal_code: base.shipping_postal_code,
    shipping_country: base.shipping_country,
    notes: base.notes,
    active: base.active,
  }
}

describe('contacts API client', () => {
  it('lists contacts with role, active, search, and cursor parameters', async () => {
    const { api, calls } = client(() =>
      jsonResponse({ items: [contact(7, 'Acme Ltd')], next_after: 7 }),
    )

    const page = await api.listContacts('acme', {
      limit: 25,
      after: 5,
      role: 'vendor',
      active: false,
      q: ' acme ',
    })

    expect(page.next_after).toBe(7)
    expect(calls).toHaveLength(1)
    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.pathname).toBe(`${BASE}/contacts`)
    expect(url.searchParams.get('limit')).toBe('25')
    expect(url.searchParams.get('after')).toBe('5')
    expect(url.searchParams.get('role')).toBe('vendor')
    expect(url.searchParams.get('active')).toBe('false')
    expect(url.searchParams.get('q')).toBe('acme')
    expect(calls[0].method).toBe('GET')
    expect(calls[0].headers.get('Authorization')).toBe('Bearer staff-token')
    expect(calls[0].headers.get('Content-Type')).toBeNull()
    expect(calls[0].body).toBeUndefined()
  })

  it('omits empty query parameters', async () => {
    const { api, calls } = client(() => jsonResponse({ items: [], next_after: null }))

    await api.listContacts('acme', { q: '   ' })

    const url = new URL(calls[0].url, 'http://line.test')
    expect(url.search).toBe('')
  })

  it('loads one contact by public id', async () => {
    const { api, calls } = client(() => jsonResponse(contact(9, 'Ada Lovelace')))

    const result = await api.getContact('acme', 9)

    expect(result.display_name).toBe('Ada Lovelace')
    expect(calls[0].method).toBe('GET')
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(`${BASE}/contacts/9`)
  })

  it('creates a contact with the exact body and no id field', async () => {
    const { api, calls } = client(() => jsonResponse(contact(11, 'New Co'), 201))

    const body = payload('New Co')
    const result = await api.createContact('acme', body)

    expect(result.id).toBe(11)
    expect(calls[0].method).toBe('POST')
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(`${BASE}/contacts`)
    expect(calls[0].headers.get('Content-Type')).toBe('application/json')
    expect(calls[0].headers.get('Authorization')).toBe('Bearer staff-token')
    const sent = JSON.parse(String(calls[0].body)) as Record<string, unknown>
    expect(sent).toEqual(body)
    expect(sent).not.toHaveProperty('id')
    expect(sent).not.toHaveProperty('expected_updated')
  })

  it('updates a contact by id and echoes expected_updated', async () => {
    const { api, calls } = client(() =>
      jsonResponse(contact(11, 'New Co', { updated: '2026-02-02 00:00:00.000Z' })),
    )

    await api.updateContact('acme', 11, {
      ...payload('New Co'),
      expected_updated: '2026-01-01 00:00:00.000Z',
    })

    expect(calls[0].method).toBe('PUT')
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(`${BASE}/contacts/11`)
    const sent = JSON.parse(String(calls[0].body)) as Record<string, unknown>
    expect(sent.expected_updated).toBe('2026-01-01 00:00:00.000Z')
    expect(sent.display_name).toBe('New Co')
    expect(sent).not.toHaveProperty('id')
  })

  it('merges a source contact into a chosen target', async () => {
    const { api, calls } = client(() =>
      jsonResponse({
        source_id: 4,
        target: contact(5, 'Survivor'),
        moved_references: { journal_lines: 2, invoices: 1 },
      }),
    )

    const result = await api.mergeContact('acme', 4, 5)

    expect(result.source_id).toBe(4)
    expect(result.target.id).toBe(5)
    expect(result.moved_references).toEqual({ journal_lines: 2, invoices: 1 })
    expect(calls[0].method).toBe('POST')
    expect(new URL(calls[0].url, 'http://line.test').pathname).toBe(
      `${BASE}/contacts/4/actions/merge`,
    )
    expect(JSON.parse(String(calls[0].body))).toEqual({ target_id: 5 })
  })

  it('throws a typed error with the status, message, and payload on conflict', async () => {
    const body = { message: 'The contact changed. Reload it and try again.' }
    const { api } = client(() => jsonResponse(body, 409))

    await expect(
      api.updateContact('acme', 3, {
        ...payload('Acme'),
        expected_updated: '2026-01-01 00:00:00.000Z',
      }),
    ).rejects.toMatchObject({
      name: 'ContactsApiError',
      status: 409,
      message: 'The contact changed. Reload it and try again.',
      payload: body,
    })
  })

  it('reports a network failure as status 0', async () => {
    const { api } = client(() => {
      throw new Error('offline')
    })

    const failure = await api.listContacts('acme').catch((err: unknown) => err)

    expect(failure).toBeInstanceOf(ContactsApiError)
    expect((failure as ContactsApiError).status).toBe(0)
  })
})
