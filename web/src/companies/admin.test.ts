import { describe, expect, it } from 'vitest'
import {
  CompanyApiError,
} from '@/companies/api'
import { createCompanyAdminApi } from '@/companies/admin'

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === null ? '' : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

const lease = { token: 'lease-token', version: 'lease-version' }

describe('company admin API client', () => {
  it('lists and updates members with the edit lease', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createCompanyAdminApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (String(input).endsWith('/members')) {
          return jsonResponse(200, { members: [{ user_id: 'user-2', name: 'Morgan', role: 'accountant' }] })
        }
        return jsonResponse(200, { user_id: 'user-2', name: 'Morgan', role: 'custom', custom_sections: ['reports'] })
      },
    })

    const members = await api.listMembers('acme co')
    const updated = await api.updateMember('acme co', 'user-2', { role: 'custom', sections: ['reports'] }, lease)

    expect(members).toHaveLength(1)
    expect(updated.role).toBe('custom')
    expect(new URL(calls[0].url, 'http://local').pathname).toBe('/api/lineledger/companies/acme%20co/members')
    expect(new URL(calls[1].url, 'http://local').pathname).toBe(
      '/api/lineledger/companies/acme%20co/members/user-2',
    )
    expect(calls[1].init?.method).toBe('PUT')
    const headers = new Headers(calls[1].init?.headers)
    expect(headers.get('X-Edit-Lock-Token')).toBe('lease-token')
    expect(headers.get('X-Edit-Lock-Version')).toBe('lease-version')
    expect(calls[1].init?.body).toBe(JSON.stringify({ role: 'custom', sections: ['reports'] }))
  })

  it('creates, resends and revokes invitations', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createCompanyAdminApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (init?.method === 'DELETE') {
          return new Response(null, { status: 204 })
        }
        return jsonResponse(200, { id: 'inv-1', email: 'new@example.test', status: 'pending' })
      },
    })

    await api.createInvitation('acme', { email: 'new@example.test', role: 'accountant' }, lease)
    await api.resendInvitation('acme', 'inv-1', lease)
    await api.revokeInvitation('acme', 'inv-1', lease)

    expect(calls.map((call) => new URL(call.url, 'http://local').pathname)).toEqual([
      '/api/lineledger/companies/acme/invitations',
      '/api/lineledger/companies/acme/invitations/inv-1/resend',
      '/api/lineledger/companies/acme/invitations/inv-1',
    ])
    expect(calls[0].init?.method).toBe('POST')
    expect(calls[1].init?.method).toBe('POST')
    expect(calls[2].init?.method).toBe('DELETE')
  })

  it('updates branding, uploads a logo and downloads the protected bytes', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createCompanyAdminApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (String(input).includes('/branding/logo/logo') && init?.method === undefined) {
          return new Response(new Blob(['png'], { type: 'image/png' }), {
            status: 200,
            headers: { 'Content-Type': 'image/png' },
          })
        }
        return jsonResponse(200, {
          branding: { brand_name: 'Cedar Ridge', brand_initials: 'CR' },
          updated: '2026-11-28 02:00:00.000Z',
        })
      },
    })

    const saved = await api.updateBranding(
      'acme',
      { brand_name: 'Cedar Ridge', expected_updated: '2026-11-28 00:00:00.000Z' },
      lease,
    )
    const file = new File(['png'], 'mark.png', { type: 'image/png' })
    await api.uploadBrandingLogo('acme', 'logo', file, lease)
    const blob = await api.fetchBrandingLogo('acme', 'logo')

    expect(saved.branding.brand_name).toBe('Cedar Ridge')
    expect(blob.type).toBe('image/png')
    expect(calls[1].init?.body).toBeInstanceOf(FormData)
    expect(new Headers(calls[1].init?.headers).get('X-Edit-Lock-Token')).toBe('lease-token')
    expect(new Headers(calls[2].init?.headers).get('Authorization')).toBe('Bearer staff-token')
  })

  it('exposes Laravel field errors on a 422', async () => {
    const api = createCompanyAdminApi({
      fetchImpl: async () =>
        jsonResponse(422, {
          message: 'The given data was invalid.',
          errors: { email: ['An invitation has already been sent to this email address.'] },
        }),
    })

    await expect(api.createInvitation('acme', { email: 'new@example.test', role: 'accountant' })).rejects.toMatchObject({
      status: 422,
      fields: { email: ['An invitation has already been sent to this email address.'] },
    })
    await expect(api.createInvitation('acme', { email: 'new@example.test', role: 'accountant' })).rejects.toBeInstanceOf(
      CompanyApiError,
    )
  })
})
