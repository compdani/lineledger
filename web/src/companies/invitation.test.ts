import { describe, expect, it } from 'vitest'
import { createInvitationApi, InvitationApiError } from '@/companies/invitation'

function jsonResponse(status: number, body: unknown): Response {
  return new Response(body === null ? '' : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

const preview = {
  id: 'inv-1',
  company_id: 'co-1',
  company_name: 'Cedar Ridge Trading',
  company_slug: 'cedar-ridge-trading',
  email: 'new@example.test',
  role: 'accountant',
  sections: [],
  invited_by_name: 'Owner',
  expires_at: '2026-12-01T00:00:00Z',
  status: 'pending',
  expired: false,
  accepted: false,
  cancelled: false,
  registration_open: true,
}

describe('invitation acceptance API client', () => {
  it('previews a token without authentication and accepts with the staff bearer', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createInvitationApi({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (String(input).endsWith('/accept')) {
          return jsonResponse(200, { company_slug: 'cedar-ridge-trading', next: '/cedar-ridge-trading/dashboard' })
        }
        return jsonResponse(200, preview)
      },
    })

    const loaded = await api.preview('abc123')
    const accepted = await api.accept('abc123')

    expect(loaded.company_name).toBe('Cedar Ridge Trading')
    expect(loaded.registration_open).toBe(true)
    expect(accepted.next).toBe('/cedar-ridge-trading/dashboard')
    expect(new URL(calls[0].url, 'http://local').pathname).toBe('/api/lineledger/invitations/abc123')
    expect(new Headers(calls[0].init?.headers).get('Authorization')).toBe('Bearer staff-token')
    expect(new URL(calls[1].url, 'http://local').pathname).toBe('/api/lineledger/invitations/abc123/accept')
    expect(calls[1].init?.method).toBe('POST')
  })

  it('registers a new user through the invitation token', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const api = createInvitationApi({
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        return jsonResponse(201, { company_slug: 'cedar-ridge-trading', next: '/login' })
      },
    })

    const result = await api.register('abc123', {
      name: 'New Hire',
      email: 'new@example.test',
      password: 'CorrectHorseBattery9!',
      passwordConfirm: 'CorrectHorseBattery9!',
      terms: true,
    })

    expect(result.next).toBe('/login')
    expect(new URL(calls[0].url, 'http://local').pathname).toBe('/api/lineledger/invitations/abc123/register')
    expect(calls[0].init?.body).toBe(
      JSON.stringify({
        name: 'New Hire',
        email: 'new@example.test',
        password: 'CorrectHorseBattery9!',
        password_confirm: 'CorrectHorseBattery9!',
        terms: true,
      }),
    )
  })

  it('exposes validation fields and closed registration', async () => {
    let response = jsonResponse(422, {
      message: 'The given data was invalid.',
      errors: { password: ['Use at least 12 characters.'] },
    })
    const api = createInvitationApi({ fetchImpl: async () => response })

    await expect(
      api.register('abc123', {
        name: 'New Hire',
        email: 'new@example.test',
        password: 'short',
        passwordConfirm: 'short',
        terms: true,
      }),
    ).rejects.toMatchObject({ status: 422, fields: { password: ['Use at least 12 characters.'] } })

    response = jsonResponse(403, { message: 'Registration is currently closed.' })
    await expect(api.preview('abc123')).rejects.toBeInstanceOf(InvitationApiError)
  })
})
