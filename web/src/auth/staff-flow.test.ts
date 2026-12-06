import { afterEach, describe, expect, it } from 'vitest'
import { STAFF_COLLECTION } from './constants'
import { resetClients, useClients } from './clients'
import { clearRememberedMe, validateSession } from './session'
import { completeStaffSignIn, resendStaffOtp, startStaffSignIn } from './staff'
import { authRecord, installFetch, testClient, tokenWithExp, type CapturedCall } from './testing'

const me = {
  id: 'user-1',
  email: 'ada@example.test',
  name: 'Ada',
  locale: 'en',
  audience: 'staff',
  companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
}

afterEach(() => {
  resetClients()
  clearRememberedMe()
})

describe('staff password then OTP', () => {
  it('keeps the MFA id in memory and submits it with the native OTP call', async () => {
    const { client, storage } = testClient('staff')
    const seen: CapturedCall[] = []
    const fetchMock = installFetch((call) => {
      seen.push(call)
      if (call.url.endsWith(`/api/collections/${STAFF_COLLECTION}/auth-with-password`)) {
        return { status: 401, json: { mfaId: 'mfa-1', message: 'An authentication attempt failed.' } }
      }
      if (call.url.endsWith(`/api/collections/${STAFF_COLLECTION}/request-otp`)) {
        return { status: 200, json: { otpId: 'otp-1' } }
      }
      if (call.url.endsWith(`/api/collections/${STAFF_COLLECTION}/auth-with-otp`)) {
        return { status: 200, json: { token: tokenWithExp(8 * 60 * 60), record: authRecord() } }
      }
      if (call.url.endsWith('/api/lineledger/me')) {
        return { status: 200, json: me }
      }
      return { status: 500, json: { message: 'unexpected ' + call.url } }
    })

    try {
      const started = await startStaffSignIn(client, 'Ada@Example.Test', 'CorrectHorse1!')
      expect(started.ok).toBe(true)
      if (!started.ok) {
        return
      }
      expect(started.challenge.mfaId).toBe('mfa-1')
      expect(storage.getItem('ll.auth.staff')).toBeNull()

      const done = await completeStaffSignIn(client, started.challenge, '12345678')
      expect(done.ok).toBe(true)
      if (done.ok) {
        expect(done.me.companies[0]?.slug).toBe('acme')
      }

      const otpCall = seen.find((call) => call.url.endsWith('/auth-with-otp'))
      expect(otpCall?.body).toEqual({ otpId: 'otp-1', password: '12345678', mfaId: 'mfa-1' })
      expect(otpCall?.url.includes('mfaId=')).toBe(false)
      expect(seen.some((call) => call.url.includes('/auth-refresh'))).toBe(false)
      expect(seen.find((call) => call.url.endsWith('/auth-with-password'))?.body).toEqual({
        identity: 'ada@example.test',
        password: 'CorrectHorse1!',
      })
    } finally {
      fetchMock.restore()
    }
  })

  it('sends the Turnstile token in the password request body', async () => {
    const { client } = testClient('staff')
    const seen: CapturedCall[] = []
    const fetchMock = installFetch((call) => {
      seen.push(call)
      if (call.url.endsWith(`/api/collections/${STAFF_COLLECTION}/auth-with-password`)) {
        return { status: 401, json: { mfaId: 'mfa-1', message: 'An authentication attempt failed.' } }
      }
      return { status: 200, json: { otpId: 'otp-1' } }
    })
    try {
      await startStaffSignIn(client, 'ada@example.test', 'CorrectHorse1!', Date.now(), 'challenge-token')
      expect(seen.find((call) => call.url.endsWith('/auth-with-password'))?.body).toEqual({
        identity: 'ada@example.test',
        password: 'CorrectHorse1!',
        turnstileToken: 'challenge-token',
      })
    } finally {
      fetchMock.restore()
    }
  })

  it('shows a failed password as invalid credentials', async () => {
    const { client } = testClient('staff')
    const fetchMock = installFetch(() => ({ status: 400, json: { message: 'Failed to authenticate.' } }))
    try {
      const started = await startStaffSignIn(client, 'ada@example.test', 'wrong-password')
      expect(started.ok).toBe(false)
      if (!started.ok) {
        expect(started.failure.code).toBe('invalid_credentials')
      }
      expect(client.authStore.token).toBe('')
    } finally {
      fetchMock.restore()
    }
  })

  it('can retry a failed initial OTP request with the original password challenge', async () => {
    const { client } = testClient('staff')
    let otpRequests = 0
    const fetchMock = installFetch((call) => {
      if (call.url.endsWith('/auth-with-password')) {
        return { status: 401, json: { mfaId: 'mfa-1' } }
      }
      if (call.url.endsWith('/request-otp') && ++otpRequests === 2) {
        return { status: 200, json: { otpId: 'otp-2' } }
      }
      return { status: 503, json: {} }
    })
    try {
      const started = await startStaffSignIn(client, 'ada@example.test', 'CorrectHorse1!')
      expect(started).toMatchObject({ ok: false, challenge: { mfaId: 'mfa-1', otpId: '' } })
      if (started.challenge) {
        const retried = await resendStaffOtp(client, started.challenge)
        expect(retried).toMatchObject({ ok: true, challenge: { mfaId: 'mfa-1', otpId: 'otp-2' } })
      }
    } finally {
      fetchMock.restore()
    }
  })

  it('discards a password-only token instead of entering the app', async () => {
    const { client } = testClient('staff')
    const fetchMock = installFetch(() => ({
      status: 200,
      json: { token: tokenWithExp(60), record: authRecord() },
    }))
    try {
      const started = await startStaffSignIn(client, 'ada@example.test', 'CorrectHorse1!')
      expect(started.ok).toBe(false)
      if (!started.ok) {
        expect(started.failure.code).toBe('mfa_missing')
      }
      expect(client.authStore.token).toBe('')
    } finally {
      fetchMock.restore()
    }
  })

  it('refuses auth-refresh before the request is sent', async () => {
    const { client } = testClient('staff')
    const fetchMock = installFetch(() => ({ status: 500, json: {} }))
    try {
      await expect(client.collection(STAFF_COLLECTION).authRefresh()).rejects.toThrow(/does not refresh/)
      expect(fetchMock.calls).toHaveLength(0)
    } finally {
      fetchMock.restore()
    }
  })

  it('validates a reloaded staff session with /me and clears an expired token', async () => {
    const { client, storage } = testClient('staff')
    useClients({
      staff: client,
      customer: testClient('customer').client,
      employee: testClient('employee').client,
    })
    client.authStore.save(tokenWithExp(-30), authRecord())
    await expect(validateSession('staff')).rejects.toMatchObject({ code: 'session_invalid' })
    expect(storage.getItem('ll.auth.staff')).toBeNull()

    client.authStore.save(tokenWithExp(60), authRecord())
    const fetchMock = installFetch((call) => {
      expect(call.url.endsWith('/api/lineledger/me')).toBe(true)
      expect(call.authorization).toBe(client.authStore.token)
      return { status: 200, json: me }
    })
    try {
      const loaded = await validateSession('staff')
      expect(loaded.audience).toBe('staff')
      expect(fetchMock.calls.some((call) => call.url.includes('/auth-refresh'))).toBe(false)
    } finally {
      fetchMock.restore()
    }
  })
})
